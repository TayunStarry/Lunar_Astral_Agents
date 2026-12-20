package logbuf

import (
	"bufio"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// 日志分类模块标签（与各子系统 logger 模块名保持一致，避免反向依赖具体包）。
const (
	// lunarModule 月华-对话系统（Go 原生人格层、心愿链路、记忆与资源统一使用 LunarCore）
	lunarModule = "LunarCore"
	// lifeModule 月华-生活系统
	lifeModule = "Life"
	// viewingModule 哔哩观影（归属生活系统）
	viewingModule = "BilibiliViewer"
	// creatorModule 月华-生活-自由创作（归属生活系统）
	creatorModule = "自由创作"
	// fileEditorModule 文件编辑智能体（归属生活系统）
	fileEditorModule = "文件编辑"
	// runtimeModule 月华私有运行时（仅为生活-创作服务，故归入生活）
	runtimeModule = "Runtime"
	// drawModule 绘图模块的日志模块标签（multimodal_analysis/module）
	drawModule = "MultimodalAnalysis"
	// tickModule 后勤 Tick 调度
	tickModule = "TickLoop"
	// agentEndpointModule 外部推理直驱入口
	agentEndpointModule = "AgentEndpoint"
)

// Install 装配统一日志处理管线（幂等）：
//  1. 以管道接管 os.Stdout/os.Stderr，后台逐行扫描送入原始日志缓冲；
//  2. 注册 logger 日志钩子，按模块/级别路由到各日志视图缓冲。
//
// 必须在宿主程序启动最早期（任何子系统装配前）调用，确保启动期日志不逃逸到终端。
func Install() {
	pipelineOnce.Do(func() {
		// ==== stdout/stderr 管道接管 ====
		stdoutR, stdoutW, err := os.Pipe()
		if err == nil {
			// 渲染目标：继承来的 stdout 未必可用（被重定向 / NUL / 只写句柄），
			// 需要时改由控制台设备句柄承担（见 console.go）
			inheritedStdout := os.Stdout
			realStdout = resolveRenderTarget()
			realStderr = os.Stderr
			os.Stdout = stdoutW
			os.Stderr = stdoutW
			// logger 的结构化日志由下面的钩子单一供源进入「原始日志」视图，
			// 底层输出丢弃，避免同一行经管道再走一遍造成重复。
			logger.SetOutput(io.Discard)
			// 标准库 log 也必须改道：它内部持有的是「init 时的 os.Stderr 文件对象」
			// （即真实控制台），只替换 os.Stderr 变量对它无效。漏掉这一步时，
			// httputil / net/http 等库用 log.Printf 打的错误会直接糊在 TUI 界面上
			// （实测：`httputil: ReverseProxy read error during body copy` 就是这么漏出来的）。
			log.SetOutput(stdoutW)
			intercepted = true

			// ==== 进程级标准流接管：拦住进程内原生库的直写 ====
			// 上面换掉的只是 Go 层输出，**进程级标准句柄与 CRT 的 fd 1/2 仍指向真实控制台**。
			// OmniVoice TTS 引擎以 DLL 形式在进程内加载（selenode_runtime/cpp/omnivoice_tts），其
			// maskgit-tts.h 的逐步骤 fprintf(stderr, "[MaskGIT-Step] 25/32 demask=12 …")
			// 与 backend.h 的内核日志桥 fputs(text, stderr) 就这样一帧帧打在 TUI 界面上
			// （实测故障：合成语音时整屏被进度行刷乱）。把标准句柄槽与 CRT 的 fd 1/2 一并接到
			// 本管道后，原生输出与 Go 输出同一口径：只进「原始日志」视图。
			// 仅在渲染目标已是自取句柄时执行——否则接管会把界面正在用的句柄关掉（见 console.go）。
			if f, ok := realStdout.(*os.File); ok && f != inheritedStdout {
				if note := captureNativeStdio(stdoutW); note != "" {
					pushScrubbedLog(SourceRaw, "WARN", "TUI", "", "进程级标准流接管不完整（"+note+"），原生库诊断可能仍直写终端")
				}
			}

			go scanPipeLines(stdoutR)
		}

		// ==== logger 结构化日志钩子 ====
		logger.SetLogHook(routeLogRecord)

		// ==== 运行实况采样器 ====
		initSampler()
		go samplerLoop()

		// ==== 旁路落盘：进程被原生层 abort / panic 杀掉后仍可诊断 ====
		appendLogFile("INFO", "TUI", "日志管线",
			"管线已接管；落盘 local_data/logs/app-"+time.Now().Format("20060102")+".log")
	})
}

// scanPipeLines 逐行扫描管道内容并送入原始日志缓冲。
func scanPipeLines(r *os.File) {
	defer r.Close()

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		lines := ScrubLogText(scanner.Text())
		if len(lines) == 0 {
			continue
		}
		for _, line := range lines {
			appendLogFile("RAW", "stdout", "", line)
			PushLog(LogLine{
				Time:   time.Now(),
				Source: "stdout",
				Level:  "RAW",
				Text:   line,
			}, SourceRaw)
		}
	}
	if err := scanner.Err(); err != nil {
		PushLog(LogLine{
			Time:   time.Now(),
			Source: "stdout",
			Level:  "ERROR",
			Text:   "stdout 管道扫描异常: " + err.Error(),
		}, SourceRaw)
	}
}

// routeLogRecord logger 钩子：按模块/级别分类路由
func routeLogRecord(level, module, sub, msg string) {
	// 结构化日志同样要清洗：消息体可能内嵌彩色工具输出或含 \r 的进度串
	// （例如把引擎原始输出整段塞进一条日志的场合）。
	text := ScrubSingleLine(msg)
	if text == "" {
		return
	}
	appendLogFile(level, module, sub, text)
	line := LogLine{
		Time:   time.Now(),
		Source: "log",
		Level:  level,
		Module: module,
		Sub:    sub,
		Text:   text,
	}
	// 原始日志视图接收全量
	PushLog(line, SourceRaw)

	switch module {
	// 对话：月华-对话系统（人格层 / 心愿链路 / 记忆 / 资源）
	case lunarModule:
		PushLog(line, SourceDialogue)
	// 生活：生活系统 / 哔哩观影 / 创作 / 文件编辑 / 私有 js 运行时
	case lifeModule, viewingModule, creatorModule, fileEditorModule, runtimeModule:
		PushLog(line, SourceLife)
	// 绘图：绘图编排模块日志
	case drawModule:
		PushLog(line, SourceDraw)
	// 后勤：Tick 调度 / 外部推理直驱
	case tickModule, agentEndpointModule:
		PushLog(line, SourceLogistics)
	}

	// 系统警告（独立于上面分支，原始日志不受影响）
	if level == "WARN" || level == "ERROR" || level == "FATAL" {
		PushLog(line, SourceWarn)
	}
}

// PushTaskLog 功能子包日志统一出口：同时并入原始日志与功能任务缓冲。
func PushTaskLog(msg string) {
	for _, text := range ScrubLogText(msg) {
		line := LogLine{
			Time:   time.Now(),
			Source: "task",
			Level:  classifyTaskLevel(text),
			Text:   text,
		}
		appendLogFile(line.Level, "task", "", text)
		PushLog(line, SourceRaw)
		PushLog(line, SourceTask)
	}
}

// classifyTaskLevel 按文本标记推断任务日志级别（沿用 environment_repair 的 [ERROR]/[WARN] 前缀约定）
func classifyTaskLevel(msg string) string {
	switch {
	case strings.Contains(msg, "[ERROR]"), strings.Contains(msg, "✗"):
		return "ERROR"
	case strings.Contains(msg, "[WARN]"):
		return "WARN"
	default:
		return "INFO"
	}
}

// pushScrubbedLog 清洗后入缓冲：正文可能被 `\r` 拆成多行，则逐行入缓冲。
func pushScrubbedLog(source LogSource, level, module, sub, text string) {
	for _, line := range ScrubLogText(text) {
		appendLogFile(level, module, sub, line)
		PushLog(LogLine{
			Time:   time.Now(),
			Source: "stdout",
			Level:  level,
			Module: module,
			Sub:    sub,
			Text:   line,
		}, source)
	}
}
