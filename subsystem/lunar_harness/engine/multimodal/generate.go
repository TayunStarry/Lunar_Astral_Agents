package multimodal

import (
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/sound"
	"LunarSubsystem/LunarHarness/internal/asciipath"
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// StartTaskProcessor 启动任务处理协程
func StartTaskProcessor() {
	go func() {
		for task := range TaskQueue {
			ProcessTask(task)
		}
	}()
}

// normalizeOutputSubdir 归一化输出子目录名：只保留单层目录，去掉路径分隔符、
// 上级目录与 Windows 非法字符，避免调用方把图片写到多媒体目录之外。
func normalizeOutputSubdir(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return -1
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.Trim(cleaned, " .")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > 60 {
		cleaned = string(runes[:60])
	}
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || asciipath.IsASCII(cleaned) {
		return cleaned
	}
	// 子目录会拼进 sd-cli 的 -o，含中文会被按 ANSI 写坏：改用路径 crc32 派生的稳定 ASCII 名。
	return "sub-" + asciipath.HashTag(cleaned)
}

// asciiModelPath 让模型路径以 ASCII 形式交给 sd-cli；路径本身已是 ASCII 时原样返回。
func asciiModelPath(path string) string {
	alias, err := asciipath.AliasFile(config.LocalDir, path)
	if err != nil {
		if asciipath.IsASCII(path) {
			return path
		}
		logger.Warn(LogModuleDraw, "模型路径含中文且无法建立 ASCII 别名，仍按原路径传入: %v", err)
		return path
	}
	return alias
}

// CreateGenerateTask 创建生成任务
func CreateGenerateTask(prompt, negativePrompt string, batchSize, width, height, steps int, strength, cfgScale float64, seed int64, initImg string, allowSuperResolution bool, outputSubdir string) (*GenerateTask, int) {
	taskID := fmt.Sprintf("task_%d", time.Now().UnixNano())
	task := &GenerateTask{
		ID:                   taskID,
		Prompt:               prompt,
		NegativePrompt:       negativePrompt,
		BatchSize:            batchSize,
		Width:                width,
		Height:               height,
		Strength:             strength,
		Steps:                steps,
		Seed:                 seed,
		CfgScale:             cfgScale,
		InitImg:              initImg,
		AllowSuperResolution: allowSuperResolution,
		OutputSubdir:         outputSubdir,
		CreatedAt:            time.Now(),
		Status:               "queued",
	}

	// 存储任务状态
	TaskStatusMu.Lock()
	TaskStatus[taskID] = task
	TaskStatusMu.Unlock()

	// 将任务加入队列
	select {
	case TaskQueue <- *task:
		return task, len(TaskQueue)
	default:
		return nil, -1
	}
}

// ProcessTask 处理单个任务
func ProcessTask(task GenerateTask) {
	taskID := task.ID

	// 更新任务状态为运行中
	TaskStatusMu.Lock()
	task.Status = "running"
	TaskStatus[taskID] = &task
	TaskStatusMu.Unlock()
	// 模型路径按启动时应用的默认方案解析（运行期不再切换方案）。
	scheme := config.ResolveDiffusionScheme()
	schemeLabel := scheme.Name
	if schemeLabel == "" {
		schemeLabel = "默认（扁平配置）"
	}
	logger.Info(LogModuleDraw, "开始处理任务: %s（模型方案: %s）", taskID, schemeLabel)

	// 构建输出文件名
	timestamp := time.Now().Format("20060102_150405")
	outputFilename := fmt.Sprintf("%s.png", timestamp)
	baseDir := filepath.Join(config.LocalDir, "multimedia/generated")
	outputDir := baseDir
	if subdir := normalizeOutputSubdir(task.OutputSubdir); subdir != "" {
		outputDir = filepath.Join(outputDir, subdir)
	}
	outputPath := filepath.Join(outputDir, outputFilename)

	// sd-cli 按 ANSI 代码页解释命令行里的路径：含中文的输出目录会被它写成
	// 「链堝崕...」这类乱码目录（标题的 UTF-8 字节被按 GBK 落盘），
	// 而 Go 侧仍按原路径读取，于是报「读取图片文件失败: ... 找不到文件」。
	// 因此交给引擎的输出路径保持纯 ASCII，产出后再由 Go 端搬进最终目录。
	engineOutputPath, commitOutput, pathErr := asciipath.OutputPath(config.LocalDir, outputPath)
	if pathErr != nil {
		logger.Error(LogModuleDraw, "任务[%s]准备输出路径失败: %v", taskID, pathErr)
		TaskStatusMu.Lock()
		task.Status = "failed"
		task.Error = pathErr.Error()
		TaskStatus[taskID] = &task
		TaskStatusMu.Unlock()
		return
	}

	// 确保输出目录存在
	os.MkdirAll(outputDir, 0755)

	// 归一化请求参数：尺寸对齐到 32 的倍数（Qwen-Image 系列为 16× VAE 压缩 + 2×2 patch，官方要求
	// 宽高可被 32 整除；官方 2K 比例如 2528×1696 也是 32 的倍数而非 64），步数收进合理区间；
	// 调用方未指定时使用配置默认值（sd_steps / sd_image_size）。
	width, height := normalizeImageSide(task.Width), normalizeImageSide(task.Height)
	steps := task.Steps
	if steps <= 0 {
		// 方案推荐步数优先（如 turbo 的少步数），否则回落到全局 sd_steps
		steps = scheme.Steps
	}
	if steps <= 0 {
		steps = config.SDSteps
	}
	if steps < 1 {
		steps = 1
	}
	if steps > 150 {
		steps = 150
	}
	if width != task.Width || height != task.Height {
		logger.Info(LogModuleDraw, "尺寸归一化: %dx%d -> %dx%d (32 的倍数)", task.Width, task.Height, width, height)
	}
	task.Width, task.Height, task.Steps = width, height, steps

	// 随机种子：请求未指定（<=0）时生成一个并回写任务。
	// 引擎默认种子固定为 42，不显式传参会导致每次构图完全一致，这里统一改成"随机且可复现"。
	if task.Seed <= 0 {
		task.Seed = time.Now().UnixNano() & 0x7FFFFFFF
		if task.Seed == 0 {
			task.Seed = 1
		}
	}

	// 构建命令参数（模型路径取自本任务的方案快照）
	args := []string{
		"--diffusion-model", asciiModelPath(scheme.DiffusionModel),
		"--vae", asciiModelPath(scheme.VariationalModel),
		"--llm", asciiModelPath(scheme.PromptAnalysisModel),
		"--cfg-scale", fmt.Sprintf("%.2f", task.CfgScale),
		"--steps", fmt.Sprintf("%d", steps),
		"-H", fmt.Sprintf("%d", height),
		"-W", fmt.Sprintf("%d", width),
		"--seed", fmt.Sprintf("%d", task.Seed),
		"-o", engineOutputPath,
		"-p", task.Prompt,
	}

	// 采样策略：auto 表示不传参，由 sd.cpp 按模型自动选择（本模型为 euler + flux 调度）
	if v := strings.TrimSpace(config.SDSampler); v != "" && !strings.EqualFold(v, "auto") {
		args = append(args, "--sampling-method", v)
	}
	if v := strings.TrimSpace(config.SDScheduler); v != "" && !strings.EqualFold(v, "auto") {
		args = append(args, "--scheduler", v)
	}
	if config.SDFlowShift > 0 {
		args = append(args, "--flow-shift", fmt.Sprintf("%.3f", config.SDFlowShift))
	}
	// 扩散模型 flash attention：速度换数值精度，排查方块伪影时可关闭后对比
	if config.SDFlashAttention {
		args = append(args, "--diffusion-fa")
	}

	// 添加负面提示词
	if task.NegativePrompt != "" {
		args = append(args, "-n", task.NegativePrompt)
	}

	// 图生图参数
	if task.InitImg != "" && task.InitImg != "null" {
		initImgPath := filepath.Join(config.LocalDir, task.InitImg)
		if _, err := os.Stat(initImgPath); err == nil {
			initImgArg := initImgPath
			if alias, aliasErr := asciipath.AliasFile(config.LocalDir, initImgPath); aliasErr != nil {
				logger.Warn(LogModuleDraw, "参考图路径含中文且无法转为 ASCII 别名，仍按原路径传入: %v", aliasErr)
			} else {
				initImgArg = alias
			}
			args = append(args, "--init-img", initImgArg)
			args = append(args, "--strength", fmt.Sprintf("%.2f", task.Strength))
		}
		// 多模态提示词模型（随方案成套切换）
		if scheme.PromptMmprojModel != "" {
			args = append(args, "--llm_vision", asciiModelPath(scheme.PromptMmprojModel))
		}
	}

	// 批处理数量
	if task.BatchSize > 1 {
		args = append(args, "-b", fmt.Sprintf("%d", task.BatchSize))
	}
	// 超分参数
	//
	// 说明：`--hires-denoising-strength` 单独传是**无效的** —— sd.cpp 的二次采样需要
	// `--hires` 才会启用（该 flag 本工程从未传递），因此此前那行参数只是让人误以为
	// 存在一次「高分辨率再扩散」。超分走的是 RealESRGAN 放大（--upscale-model），
	// 不做二次去噪，构图与细节不会再变。这里显式删掉误导性参数。
	if task.AllowSuperResolution && scheme.RealESRGANModel != "" {
		args = append(args, "--upscale-model", asciiModelPath(scheme.RealESRGANModel))
	}

	// 执行显存守卫：可用显存不足时先卸载月华模型, 并记录守卫后的可用显存
	freeMiB := 0
	if config.ImageVRAMGuardHook != nil {
		free, err := config.ImageVRAMGuardHook()
		freeMiB = free
		if err != nil {
			logger.Warn(LogModuleDraw, "显存守卫执行失败: %v", err)
		}
	}

	// 守卫后显存仍吃紧时, 让 sd.cpp 把权重驻留内存、按需载入显存（计算仍在 GPU）, 避免爆显存
	switch strings.ToLower(strings.TrimSpace(config.SDOffloadToCPU)) {
	case "always", "true":
		args = append(args, "--offload-to-cpu")
		logger.Info(LogModuleDraw, "sd.cpp 权重内存卸载: always")
	case "off", "false", "no":
		// 显式禁用
	default: // auto
		if freeMiB > 0 && freeMiB < config.ImageVRAMGuardMiB {
			args = append(args, "--offload-to-cpu")
			logger.Info(LogModuleDraw, "可用显存 %d MiB 不足, sd.cpp 启用权重内存卸载", freeMiB)
		}
	}

	// 显存预算：交给 sd.cpp 做图切割执行（GiB，支持 cuda0=9 形式）；未配置时由 --auto-fit 自动管理
	if v := strings.TrimSpace(config.SDMaxVRAM); v != "" {
		args = append(args, "--max-vram", v)
		logger.Info(LogModuleDraw, "sd.cpp 显存预算: %s GiB", v)
	}

	// ==== VAE 解码路径（必须在启动引擎前定死）====
	//
	// 实测（RTX 4070 12GB + Qwen-Image 2.1，wan_vae bf16，1024×1536）：
	//   - 整帧解码（im2col 卷积）需要 12475–15689 MiB，守卫后可用约 10850–10990 MiB
	//     → 必然失败；sd.cpp 失败后**自行**改用空间分片（`backend_fit.cpp:506`），
	//     而 wan_vae 的分片接缝会留下硬边纯白方块（实测 17×16 px，右边界正落在
	//     512px = 32 latent 的分片边界上）；
	//   - 整帧解码改用 direct conv 后显存大降，实测可在 12GB 卡上直接成功，
	//     解码 3.81s；与 CPU 全帧解码像素比对：最大差 1/255、98.9% 像素完全相同；
	//   - 整段 CPU 解码同样无接缝，但 1024×1536 实测要 197.93s。
	// 因此按「整帧 GPU → GPU + direct conv → CPU」三档退让，绝不落到空间分片。
	plan := resolveVAEDecode(width, height, freeMiB, vaeBackendMode(), config.SDVaeConvDirect)
	switch {
	case plan.onCPU:
		logger.Info(LogModuleDraw, "VAE 解码在 CPU 上进行: %s", plan.why)
	case plan.convDirect:
		logger.Info(LogModuleDraw, "VAE 解码在 GPU 上进行（direct conv）: %s", plan.why)
	default:
		logger.Info(LogModuleDraw, "VAE 解码在 GPU 上进行: %s", plan.why)
	}
	if plan.convDirect {
		args = append(args, "--vae-conv-direct")
	}

	// VAE 分片解码：默认 off。只有显式要求（always）或「显式要求 GPU 且显存放不下」时
	// 才传入分片几何——分片一定会在接缝处留白块，能不用就不用。
	needVAETiling := false
	switch strings.ToLower(strings.TrimSpace(config.SDVaeTiling)) {
	case "always", "true", "on":
		needVAETiling = true
	case "off", "false", "no":
		needVAETiling = false
	default: // auto
		needVAETiling = !plan.onCPU && vaeBackendMode() == "gpu"
	}
	if needVAETiling {
		args = append(args, "--vae-tiling")
		if v := strings.TrimSpace(config.SDVaeTileSize); v != "" {
			args = append(args, "--vae-tile-size", v)
		}
		if config.SDVaeTileOverlap > 0 {
			args = append(args, "--vae-tile-overlap", fmt.Sprintf("%.2f", config.SDVaeTileOverlap))
		}
		logger.Warn(LogModuleDraw,
			"sd.cpp 启用 VAE 分片解码 (%dx%d)：分片接缝可能出现硬边纯色方块，仅建议在无法整段解码时使用", width, height)
	}

	// 运行时后端分配：sd.cpp 的 --backend 接受**逗号列表**（如 clip=cpu,vae=cuda0）。
	// 必须合并成一条：分多次传 --backend 由解析器互相覆盖，依赖它等于赌实现细节。
	backendSpecs := make([]string, 0, 2)
	if config.SDTextEncoderOnCPU {
		backendSpecs = append(backendSpecs, "te=cpu") // 提示词编码器（--llm）不占显存
	}
	if plan.onCPU {
		backendSpecs = append(backendSpecs, "vae=cpu")
	}
	if len(backendSpecs) > 0 {
		args = append(args, "--backend", strings.Join(backendSpecs, ","))
	}

	// 显示命令参数，正确分组
	logger.Info(LogModuleDraw, "执行命令参数:")
	logger.Info(LogModuleDraw, "  程序: %s", config.VisualEngine)

	// 正确分组显示参数
	for i := 0; i < len(args); i++ {
		current := args[i]

		// 检查是否是带值的参数
		isValueParam := false
		value := ""

		if strings.HasPrefix(current, "-") || strings.HasPrefix(current, "--") {
			// 这是一个参数
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.HasPrefix(args[i+1], "--") {
				// 下一个不是参数，是值
				value = args[i+1]
				i++ // 跳过值
				isValueParam = true
			}
		}

		if isValueParam {
			logger.Info(LogModuleDraw, "  参数: %s %s", current, value)
		} else {
			logger.Info(LogModuleDraw, "  参数: %s", current)
		}
	}

	// 执行命令
	cmd := exec.Command(config.VisualEngine, args...)

	// 捕获标准输出和错误输出
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	if err := cmd.Start(); err != nil {
		logger.Error(LogModuleDraw, "任务[%s]执行失败: %v", taskID, err)
		TaskStatusMu.Lock()
		task.Status = "failed"
		task.Error = err.Error()
		TaskStatus[taskID] = &task
		TaskStatusMu.Unlock()
		return
	}

	// 引擎输出接入统一日志：已注入钩子（TUI）时按行切分后由 TUI 排版显示，
	// 未注入时（桌面构建）直写终端，行为与之前一致
	stdoutWriter := newEngineLogWriter("stdout", os.Stdout)
	stderrWriter := newEngineLogWriter("stderr", os.Stderr)

	go func() {
		_, _ = io.Copy(stdoutWriter, stdout)
		stdoutWriter.Close()
	}()

	go func() {
		_, _ = io.Copy(stderrWriter, stderr)
		stderrWriter.Close()
	}()

	// 等待命令完成
	err := cmd.Wait()
	if err == nil {
		// 引擎写入的是 ASCII 落点，搬回最终目录（两者相同则无需搬运）。
		err = commitOutput()
	}

	// 图片创建完成：立即登记句柄（写入档判重），产物在生成的当下就进入资源库，
	// 不必等下次启动扫描。判定为重复时写入件已被收回，outputPath 改写为实际存活路径，
	// 后面的结果回传与客户端通知用的都是它，不回传已被收回的路径。
	if err == nil {
		outputPath, task.Handle = registerGeneratedOutput(outputPath)
	}

	TaskStatusMu.Lock()
	if err != nil {
		logger.Error(LogModuleDraw, "任务[%s]执行失败: %v", taskID, err)
		task.Status = "failed"
		task.Error = err.Error()
	} else {
		logger.Info(LogModuleDraw, "任务[%s]已完成", taskID)
		logger.Info(LogModuleDraw, "生成结果: ./%s", outputPath)
		task.Status = "completed"
		task.ResultPath = outputPath
	}
	completedTask := &task
	TaskStatus[taskID] = completedTask
	TaskStatusMu.Unlock()

	// 图像产出完成：由 Go 层统一播放完成提示音（与前端无关，带节流）
	if err == nil {
		sound.Notify()
	}

	// 通知等待的客户端
	NotifyWaitClients(taskID, completedTask)
}

// NotifyWaitClients 通知等待的客户端任务完成
func NotifyWaitClients(taskID string, task *GenerateTask) {
	WaitClientsMu.RLock()
	ch, exists := WaitClients[taskID]
	WaitClientsMu.RUnlock()

	if exists {
		ch <- task
		close(ch)

		WaitClientsMu.Lock()
		delete(WaitClients, taskID)
		WaitClientsMu.Unlock()
	}
}

// GetTaskStatus 获取任务状态
func GetTaskStatus(taskID string) (*GenerateTask, bool) {
	TaskStatusMu.RLock()
	defer TaskStatusMu.RUnlock()
	task, exists := TaskStatus[taskID]
	return task, exists
}

// RegisterWaitClient 注册等待客户端
func RegisterWaitClient(taskID string) chan *GenerateTask {
	ch := make(chan *GenerateTask, 1)
	WaitClientsMu.Lock()
	WaitClients[taskID] = ch
	WaitClientsMu.Unlock()
	return ch
}

// RemoveWaitClient 移除等待客户端
func RemoveWaitClient(taskID string) {
	WaitClientsMu.Lock()
	delete(WaitClients, taskID)
	WaitClientsMu.Unlock()
}

// GenerateImage 生成图片并等待完成，返回图片路径和base64编码
func GenerateImage(prompt, negativePrompt string, batchSize, width, height, steps int, strength, cfgScale float64, seed int64, initImg string, allowSuperResolution bool, outputSubdir string) (map[string]any, error) {
	// 检查是否允许使用扩散生成
	if !config.AllowDiffusion {
		return nil, fmt.Errorf("未启用[扩散生成]功能")
	}

	// 验证参数
	if prompt == "" {
		return nil, fmt.Errorf("提示词不能为空")
	}

	// 创建任务（模型路径在任务执行时按启动时应用的默认方案解析）
	task, _ := CreateGenerateTask(prompt, negativePrompt, batchSize, width, height, steps, strength, cfgScale, seed, initImg, allowSuperResolution, outputSubdir)

	if task == nil {
		return nil, fmt.Errorf("任务队列已满")
	}

	// 注册等待客户端
	ch := RegisterWaitClient(task.ID)

	// 等待任务完成
	completedTask := <-ch

	// 检查任务状态
	if completedTask.Status == "failed" {
		return nil, fmt.Errorf("任务执行失败: %s", completedTask.Error)
	}

	// 读取生成的图片文件
	imageData, err := os.ReadFile(completedTask.ResultPath)
	if err != nil {
		return nil, fmt.Errorf("读取图片文件失败: %v", err)
	}

	// 生成base64编码
	base64Data := base64.StdEncoding.EncodeToString(imageData)

	// 构造返回结果：尺寸与种子回传任务归一化后的实际值（尺寸对齐后的边长、随机种子），
	// 便于调用方复现同一张图（原先回传的是请求原值，未指定时为 0）。
	result := map[string]any{
		"path":   completedTask.ResultPath,
		"handle": completedTask.Handle,
		"base64": base64Data,
		"width":  completedTask.Width,
		"height": completedTask.Height,
		"seed":   completedTask.Seed,
	}

	return result, nil
}

// UpscaleImage 对已有图片执行 RealESRGAN 超分辨率放大（4x，sd-cli -M upscale 纯超分管线）
// 输入图片字节写入临时文件供引擎读取，放大结果写入多媒体生成目录并返回 base64 与尺寸
func UpscaleImage(imageData []byte) (map[string]any, error) {
	// 与扩散生成共用功能开关
	if !config.AllowDiffusion {
		return nil, fmt.Errorf("未启用[扩散生成]功能")
	}
	if len(imageData) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}
	// 超分模型跟随启动时应用的默认方案（未配置方案时回退扁平配置）
	upscaleModel := config.ResolveDiffusionScheme().RealESRGANModel
	if strings.TrimSpace(upscaleModel) == "" {
		return nil, fmt.Errorf("未配置超分模型（real_esrgan_model）")
	}

	// 输入写入临时文件（sd-cli 只接受文件路径），结束后清理
	inputFile, err := os.CreateTemp("", "lunar_upscale_in_*.png")
	if err != nil {
		return nil, fmt.Errorf("创建超分输入临时文件失败: %v", err)
	}
	inputPath := inputFile.Name()
	defer os.Remove(inputPath)
	if _, err1 := inputFile.Write(imageData); err1 != nil {
		inputFile.Close()
		return nil, fmt.Errorf("写入超分输入临时文件失败: %v", err1)
	}
	inputFile.Close()

	// 输出写入多媒体生成目录
	os.MkdirAll(filepath.Join(config.LocalDir, "multimedia/generated"), 0755)
	outputPath := filepath.Join(config.LocalDir, "multimedia/generated", fmt.Sprintf("upscale_%s.png", time.Now().Format("20060102_150405")))
	writeOutputPath, commitOutput, pathErr := asciipath.OutputPath(config.LocalDir, outputPath)
	if pathErr != nil {
		return nil, fmt.Errorf("准备超分输出路径失败: %v", pathErr)
	}
	// 临时目录的父路径（用户目录）也可能含中文，输入同样换成 ASCII 别名。
	inputArg := inputPath
	if alias, aliasErr := asciipath.AliasFile(config.LocalDir, inputPath); aliasErr == nil {
		inputArg = alias
	}

	// 纯超分管线：不加载扩散模型，仅 RealESRGAN 放大
	args := []string{
		"-M", "upscale",
		"--upscale-model", asciiModelPath(upscaleModel),
		"-i", inputArg,
		"-o", writeOutputPath,
	}
	logger.Info(LogModuleDraw, "图像超分: %s %s", config.VisualEngine, strings.Join(args, " "))

	cmd := exec.Command(config.VisualEngine, args...)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	stdoutWriter := newEngineLogWriter("stdout", os.Stdout)
	stderrWriter := newEngineLogWriter("stderr", os.Stderr)
	go func() { _, _ = io.Copy(stdoutWriter, stdout); stdoutWriter.Close() }()
	go func() { _, _ = io.Copy(stderrWriter, stderr); stderrWriter.Close() }()

	if err1 := cmd.Run(); err1 != nil {
		logger.Error(LogModuleDraw, "图像超分执行失败: %v", err1)
		return nil, fmt.Errorf("超分执行失败: %v", err1)
	}
	if err := commitOutput(); err != nil {
		return nil, fmt.Errorf("搬回超分结果失败: %v", err)
	}

	// 读取放大结果
	imageResult, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("读取超分结果失败: %v", err)
	}

	// 解码尺寸（仅读取头部信息，不整图解码）
	config, _, err := image.DecodeConfig(bytes.NewReader(imageResult))
	width, height := 0, 0
	if err != nil {
		logger.Warn(LogModuleDraw, "超分结果尺寸解码失败: %v", err)
	} else {
		width, height = config.Width, config.Height
	}

	// 图片创建完成：立即登记句柄（写入档判重）；判定为重复时写入件让位，
	// 这里改用实际存活路径与句柄返回。登记放在读完字节之后，避免读到已被收回的文件。
	outputPath, handle := registerGeneratedOutput(outputPath)

	logger.Info(LogModuleDraw, "图像超分完成: %s (%dx%d)", outputPath, width, height)
	sound.Notify()
	return map[string]any{
		"path":   outputPath,
		"handle": handle,
		"base64": base64.StdEncoding.EncodeToString(imageResult),
		"width":  width,
		"height": height,
	}, nil
}

// normalizeImageSide 把请求边长归一化为 32 的倍数。
// 依据：Qwen-Image 2.1 为 16× VAE 压缩 + 2×2 patch 的 DiT，官方要求宽高可被 32 整除；
// 官方 2K 比例（如 3:2 的 2528×1696）也是 32 的倍数而非 64，因此这里按 32 对齐而不是 64。
// 调用方未指定（<=0）时使用配置默认边长 sd_image_size。
func normalizeImageSide(side int) int {
	const minSide, maxSide, align = 256, 2816, 32
	if side <= 0 {
		side = config.SDImageSize
	}
	if side <= 0 {
		side = 1024
	}
	if side < minSide {
		side = minSide
	}
	if side > maxSide {
		side = maxSide
	}
	side = min((side+align/2)/align*align, maxSide)
	return side
}

// ==== VAE 解码路径决策 ====

// vaeDecodeMiBPerMegapixel 整帧解码（im2col 卷积）的显存系数（MiB / 兆像素）。
//
// 标定依据（实测，Qwen-Image 2.1 的 wan_vae bf16，sd.cpp 的 model_manager 报告值）：
// 1024×1536 = 1.5 MP 需要 12475 MiB / 15689 MiB 两次报告 → 约 8300–10400 MiB/MP。
// 取 9216（9 GiB/MP）落在区间中部：
//   - 不取低值，否则 12GB 卡上 1024×1536 会被判为「放得下」，然后 OOM 触发引擎自动分片；
//   - 不取高值，否则 12GB 卡上 1024×1024（实测可全帧解码）会被白白赶去 CPU/direct conv。
const vaeDecodeMiBPerMegapixel = 9216

// vaeDecodeDirectMiBPerMegapixel direct conv 的显存系数：按普通卷积的一半估算。
// 依据：direct conv 绕开了 im2col 的 K² 倍临时缓冲，实测 1024×1536（1.5MP）
// 在可用 10.4 GB 的卡上直接成功（解码 3.81s），据此反推其需求远低于整帧 im2col。
// 取一半既留出余量，又不至于把中尺寸图误判成放不下。
const vaeDecodeDirectMiBPerMegapixel = vaeDecodeMiBPerMegapixel / 2

// vaeDecodeFixedMiB 与分辨率无关的固定开销（VAE 权重约 644 MiB + 图切割调度缓冲）
const vaeDecodeFixedMiB = 1024

// estimateVAEDecodeMiB 估算 VAE 整帧解码（普通卷积）所需的设备显存（MiB）
func estimateVAEDecodeMiB(width, height int) int {
	return vaeDecodeFixedMiB + scaleByMegapixel(width, height, vaeDecodeMiBPerMegapixel)
}

// estimateVAEDecodeDirectMiB 估算 direct conv 整帧解码所需的设备显存（MiB）
func estimateVAEDecodeDirectMiB(width, height int) int {
	return vaeDecodeFixedMiB + scaleByMegapixel(width, height, vaeDecodeDirectMiBPerMegapixel)
}

// scaleByMegapixel 按面积（兆像素）缩放显存系数；尺寸缺失时返回 0（只剩固定开销）
func scaleByMegapixel(width, height, perMP int) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	mp := float64(width) * float64(height) / (1024 * 1024)
	return int(mp * float64(perMP))
}

// vaeBackendMode 归一化 sd-vae-backend 配置（未知取值按 auto 处理）
func vaeBackendMode() string {
	switch strings.ToLower(strings.TrimSpace(config.SDVaeBackend)) {
	case "cpu":
		return "cpu"
	case "gpu":
		return "gpu"
	}
	return "auto"
}

// vaeDecodePlan VAE 解码落点：三档里必选其一
type vaeDecodePlan struct {
	onCPU      bool   // 整段 CPU 解码
	convDirect bool   // GPU 解码但改用 direct conv（省显存）
	why        string // 判定依据（写进日志）
}

// resolveVAEDecode 决定 VAE 解码落点。
//
// 三档退让：整帧 GPU → GPU + direct conv → 整段 CPU。任何一档都**不**使用空间分片，
// 因为 wan_vae 的分片接缝会在画面上留下硬边纯色方块（实测 17×16 px 纯白块）。
// 实测代价（1024×1536 / RTX 4070）：GPU 整帧失败（需 12475+ MiB），
// GPU + direct conv 解码 3.81s 且与 CPU 全帧像素等价（最大差 1/255），CPU 全帧 197.93s。
func resolveVAEDecode(width, height, freeMiB int, mode string, allowConvDirect bool) vaeDecodePlan {
	switch mode {
	case "cpu":
		return vaeDecodePlan{onCPU: true, why: "配置 sd-vae-backend=cpu"}
	case "gpu":
		return vaeDecodePlan{
			convDirect: allowConvDirect,
			why:        "配置 sd-vae-backend=gpu（显存不足时引擎会自动降级分片，接缝可能留白块）",
		}
	}

	need := estimateVAEDecodeMiB(width, height)
	if freeMiB <= 0 {
		// 显存守卫没给出可用值（未启用或取不到）：不擅自改后端，但把估算写进日志，
		// 万一引擎随后降级分片，这条记录就是唯一能对照的线索。
		return vaeDecodePlan{why: fmt.Sprintf("可用显存未知（显存守卫未启用或取不到），交给引擎决策（整帧约需 %d MiB）", need)}
	}
	if need <= freeMiB {
		return vaeDecodePlan{why: fmt.Sprintf("%dx%d 整帧解码约需 %d MiB，可用 %d MiB", width, height, need, freeMiB)}
	}
	if allowConvDirect {
		needDirect := estimateVAEDecodeDirectMiB(width, height)
		if needDirect <= freeMiB {
			return vaeDecodePlan{convDirect: true, why: fmt.Sprintf(
				"%dx%d 整帧约需 %d MiB > 可用 %d MiB，改用 direct conv（估算 %d MiB；实测与 CPU 全帧像素等价）",
				width, height, need, freeMiB, needDirect)}
		}
	}
	return vaeDecodePlan{onCPU: true, why: fmt.Sprintf(
		"%dx%d 整帧解码约需 %d MiB，超过可用 %d MiB；改 CPU 解码以免引擎自动分片", width, height, need, freeMiB)}
}
