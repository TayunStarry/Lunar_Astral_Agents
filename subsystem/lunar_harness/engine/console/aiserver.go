package console

// aiserver.go 纯 AI 服务模式（-ai-server）的控制台。
//
// 这一屏与「推理实况」同源：左栏是推理流（外部 HTTP 请求统一登记为「网络请求」），
// 右栏是指标栏（速度与命中 / 资源占用 / 服务 / 槽位在位）。数据来源与主控制台一致：
//   - 实况流：logbuf 的轮次缓冲（宿主注入 host.LiveSink 后自动写入）
//   - 计量：宿主注入的状态快照（纯服务模式自己统计，不写主控制台的持久化计量）
//   - 资源：采样器（CPU / 内存） + 宿主注入的显存 / 槽位
//
// 纯服务模式不启动侧栏与菜单：它只有「提供模型服务」这一件事，界面也只展示这件事。

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// AIServerStatus 纯 AI 服务模式的运行时状态（由宿主注入的钩子提供）。
type AIServerStatus struct {
	Addr        string         // 对外服务地址（形如 http://127.0.0.1:36789）
	Backend     string         // 选定的推理后端（cuda / cpu；空表示未知）
	Models      int            // 可装载的模型数量
	VRAMUsedMB  float64        // 已用显存（MiB）
	VRAMTotalMB float64        // 总显存（MiB；0 表示未探测到设备）
	Slots       []RuntimeSlot  // 槽位在位状态
	Stats       ModelCallStats // 本进程的模型调用计量
}

var (
	// aiServerMu 保护纯服务模式状态钩子
	aiServerMu sync.RWMutex
	// aiServerHook 读取纯服务模式状态（由宿主注入）
	aiServerHook func() AIServerStatus
)

// SetAIServerStatusHook 注入纯 AI 服务模式的状态读取能力（宿主在启动该模式前调用）。
func SetAIServerStatusHook(hook func() AIServerStatus) {
	aiServerMu.Lock()
	defer aiServerMu.Unlock()
	aiServerHook = hook
}

// getAIServerStatus 读取纯服务模式状态；未注入时返回零值。
func getAIServerStatus() AIServerStatus {
	aiServerMu.RLock()
	hook := aiServerHook
	aiServerMu.RUnlock()
	if hook == nil {
		return AIServerStatus{}
	}
	return hook()
}

// ==== 视图模型 ====

// aiServerTab 纯服务模式的两个视图
type aiServerTab int

const (
	aiTabStream aiServerTab = iota // 推理实况
	aiTabLog                       // 原始日志
)

// aiServerModel 纯 AI 服务模式的控制台模型。
//
// 用指针接收者：View 每帧都要把「已折行行数」写回模型，供滚动键按真实总行数收敛；
// 值接收者会让这份状态永远停在旧值，回看历史时滚不动。
type aiServerModel struct {
	width, height int
	tab           aiServerTab

	streamOffset int
	streamFollow bool
	streamTotal  int
	expand       bool // 展开全文：思考与输出不再截尾

	logOffset int
	logFollow bool

	snap   Snapshot       // 进程资源（采样器）
	status AIServerStatus // 引擎 / 显存 / 槽位 / 计量
}

// Init 启动状态采样 tick
func (m *aiServerModel) Init() tea.Cmd { return tickStats() }

// Update 事件处理
func (m *aiServerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case statsTickMsg:
		m.snap = GetSnapshot()
		m.status = getAIServerStatus()
		return m, tickStats()
	case notifyMsg:
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "x", "X", "q":
			return m, tea.Quit
		case "tab", "l", "L":
			if m.tab == aiTabStream {
				m.tab = aiTabLog
			} else {
				m.tab = aiTabStream
			}
			return m, nil
		case "t", "T":
			if m.tab == aiTabStream {
				m.expand = !m.expand
				m.streamFollow = true
			}
			return m, nil
		}
		height := m.bodyHeight()
		if m.tab == aiTabLog {
			if next, follow, ok := scrollKey(m.logOffset, msg.String(), len(aiServerLogLines(m.width)), height, m.logFollow); ok {
				m.logOffset, m.logFollow = next, follow
			}
			return m, nil
		}
		if next, follow, ok := scrollKey(m.streamOffset, msg.String(), m.streamTotal, height, m.streamFollow); ok {
			m.streamOffset, m.streamFollow = next, follow
		}
		return m, nil
	}
	return m, nil
}

// View 渲染整屏
func (m *aiServerModel) View() string {
	if m.width == 0 {
		return "正在初始化界面…"
	}
	f := m.frame()
	w, h := f.bodySize()

	if m.tab == aiTabLog {
		body := m.logBody(h)
		f.status = m.followStatus("原始日志", m.logFollow)
		return f.render(body)
	}

	body := m.streamBody(w, h)
	if _, railW := agentStreamWidth(w); railW == 0 {
		f.status = m.streamStatus()
	}
	return f.render(body)
}

// frame 框体骨架：标题栏右侧是监听地址与运行时长，没有侧栏（纯服务模式只有一页）
func (m *aiServerModel) frame() frame {
	return frame{
		width:   m.width,
		height:  m.height,
		brand:   "星月智能 · 模型服务",
		title:   "模型服务",
		context: m.status.Addr,
		extra:   dimStyle.Render(formatDuration(time.Since(startTime)) + " · " + time.Now().Format("15:04")),
		keys:    aiServerKeys(m),
	}
}

// bodyHeight 内容区高度（滚动步长的基准）
func (m *aiServerModel) bodyHeight() int {
	_, h := m.frame().bodySize()
	return maxInt(1, h)
}

// aiServerKeys 键位：与主控制台同源（keyHint 单份来源），只保留纯服务模式真正可做的操作
func aiServerKeys(m *aiServerModel) []keyHint {
	keys := []keyHint{kh("tab", "实况 / 日志")}
	if m.tab == aiTabStream {
		label := "展开思考"
		if m.expand {
			label = "收起思考"
		}
		keys = append(keys, kh("t", label))
	}
	return append(keys, kh("↑/↓", "滚动"), kh("f", "跟随"), kh("X", "退出"))
}

// ==== 实况视图 ====

// streamBody 实况视图：左栏推理流、右栏指标栏；窄屏只留推理流（指标退回底栏状态）。
func (m *aiServerModel) streamBody(w, h int) []string {
	streamW, railW := agentStreamWidth(w)
	inner := maxInt(20, streamW-4)
	turns := GetTurns()

	var left []string
	if len(turns) == 0 {
		m.streamTotal = 0
		left = centerBlockV(m.welcomeLines(inner), streamW, h)
	} else {
		turnGap, sectionGap := agentGapsFor(h)
		lines := agentTurnLines(turns, inner, m.expand, turnGap, sectionGap)
		m.streamTotal = len(lines)
		win, offset, _ := windowLines(lines, m.streamOffset, maxInt(1, h), m.streamFollow)
		m.streamOffset = offset
		left = win
	}
	if railW == 0 {
		return left
	}

	rail := m.statusRail(railW, h)
	sep := ruleStyle.Render(" │ ")
	body := make([]string, h)
	for i := 0; i < h; i++ {
		l, r := "", ""
		if i < len(left) {
			l = fitWidth(left[i], streamW)
		}
		if i < len(rail) {
			r = fitWidth(rail[i], railW)
		}
		body[i] = fitWidth(l, streamW) + sep + r
	}
	return body
}

// welcomeLines 空闲态引导：告诉用户服务已经在监听、从哪里发起调用
func (m *aiServerModel) welcomeLines(w int) []string {
	addr := m.status.Addr
	if addr == "" {
		addr = "等待监听地址"
	}
	lines := []string{
		"",
		selectStyle.Render("✦ 模型服务已就绪"),
		"",
		dimStyle.Render("等待外部调用："),
		valueStyle.Render("  POST " + addr + "/agent/chat/completions"),
		"",
		dimStyle.Render("右栏实时显示输出速度、缓存命中、显存与槽位在位；"),
		dimStyle.Render("tab 切到原始日志，t 展开思考，X 退出。"),
	}
	return padBlockTo(lines, minInt(maxInt(38, w), 74))
}

// streamStatus 窄屏底栏：轮数与位置（宽屏时状态已经在右栏）
func (m *aiServerModel) streamStatus() string {
	return m.followStatus(fmt.Sprintf("%d 轮 · %d 行", len(GetTurns()), m.streamTotal), m.streamFollow)
}

// followStatus 底栏状态：位置说明 + 跟随 / 暂停徽标
func (m *aiServerModel) followStatus(label string, follow bool) string {
	state := okStyle.Render("● 跟随")
	if !follow {
		state = warnStyle.Render("‖ 暂停")
	}
	return dimStyle.Render(label) + "  " + state
}

// ==== 指标栏 ====

// statusRail 右栏：速度与命中 → 资源 → 服务 → 槽位。
//
// 顺序即优先级：高度不足时先被裁掉的是槽位表，速度与命中永远留在最上面，
// 与「推理实况」右栏的取舍一致。
func (m *aiServerModel) statusRail(width, height int) []string {
	stats := m.status.Stats
	rows := []string{sectionRule("速度与命中", width), ""}
	rows = append(rows, statsRailRows(width, statsSpeedRailRows(stats), 8)...)

	rows = append(rows, "", sectionRule("资源", width), "")
	rows = append(rows, statsRailRows(width, m.resourceRows(), 8)...)

	rows = append(rows, "", sectionRule("服务", width), "")
	rows = append(rows, statsRailRows(width, m.serviceRows(), 8)...)
	// 当前模型单独排版：模型名可能很长，按显示宽度折行，不塞进定宽数值列。
	for i, l := range wrapPlain(m.currentModel(), maxInt(8, width-9)) {
		label := strings.Repeat(" ", 9)
		if i == 0 {
			label = dimStyle.Render(fitWidth("当前模型", 8)) + " "
		}
		rows = append(rows, fitWidth(label+labelStyle.Render(l), width))
	}

	if slots := m.slotRows(width); len(slots) > 0 {
		rows = append(rows, "", sectionRule("槽位", width), "")
		rows = append(rows, slots...)
	}
	return fitLines(rows, height)
}

// resourceRows 资源占用：显存 → 进程内存 → 系统可用 → CPU → Go 堆
func (m *aiServerModel) resourceRows() []statsSystemRow {
	rows := make([]statsSystemRow, 0, 6)
	if m.status.VRAMTotalMB > 0 {
		percent := 0.0
		if m.status.VRAMTotalMB > 0 {
			percent = m.status.VRAMUsedMB * 100 / m.status.VRAMTotalMB
		}
		rows = append(rows, statsSystemRow{
			"显存",
			fmt.Sprintf("%.0f/%.0f", m.status.VRAMUsedMB, m.status.VRAMTotalMB),
			"MiB", highBadStyle(percent, 80, 92),
		})
	}
	return append(rows,
		statsSystemRow{"进程内存", fmt.Sprintf("%.0f", m.snap.WorkingSetMB), "MB", valueStyle},
		statsSystemRow{"系统可用", fmt.Sprintf("%.0f", m.snap.SysAvailMB), "MB", lowBadStyle(m.snap.SysAvailMB, 2048, 512)},
		statsSystemRow{"CPU", fmt.Sprintf("%.1f", m.snap.CPUPercent), "%", highBadStyle(m.snap.CPUPercent, 50, 80)},
		statsSystemRow{"Go 堆", fmt.Sprintf("%.1f", m.snap.HeapMB), "MB", dimStyle},
	)
}

// serviceRows 服务概况：推理后端、可装载模型数、本进程已完成的请求数
func (m *aiServerModel) serviceRows() []statsSystemRow {
	backend := strings.ToUpper(m.status.Backend)
	if backend == "" {
		backend = "未知"
	}
	rows := []statsSystemRow{
		{"推理后端", backend, "", valueStyle},
		{"可用模型", fmt.Sprintf("%d", m.status.Models), "个", valueStyle},
		{"请求", thousands(m.status.Stats.Calls + m.status.Stats.UnmeteredCalls), "次", valueStyle},
	}
	if m.status.Stats.UnmeteredCalls > 0 {
		rows = append(rows, statsSystemRow{"未报用量", thousands(m.status.Stats.UnmeteredCalls), "次", dimStyle})
	}
	return rows
}

// currentModel 最近一轮上报的实测模型名（没有上报时明确为 —）
func (m *aiServerModel) currentModel() string {
	turns := GetTurns()
	if n := len(turns); n > 0 && turns[n-1].Model != "" {
		return turns[n-1].Model
	}
	return "—"
}

// slotRows 槽位表：槽位名 + 在位模型 / 未装载
func (m *aiServerModel) slotRows(width int) []string {
	if len(m.status.Slots) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.status.Slots))
	for _, slot := range m.status.Slots {
		state := faintStyle.Render("未装载")
		if slot.Loaded && slot.Model != "" {
			state = valueStyle.Render(slot.Model)
		}
		for _, l := range wrapPlain(dimStyle.Render(fitWidth(slot.Slot, 12))+" "+state, width) {
			out = append(out, l)
		}
	}
	return out
}

// ==== 日志视图 ====

// logBody 原始日志：与主控制台「系统日志 · 原始」同一份缓冲与清洗口径
func (m *aiServerModel) logBody(height int) []string {
	lines := aiServerLogLines(m.width)
	if len(lines) == 0 {
		hint := []string{
			"",
			dimStyle.Render("暂无日志"),
			"",
			faintStyle.Render("引擎装载、请求往返与运行时告警都会出现在这里"),
		}
		return centerBlockV(padBlockTo(hint, minInt(maxInt(30, m.width-16), 64)), m.width-3, maxInt(1, height))
	}
	win, offset, _ := windowLines(lines, m.logOffset, maxInt(1, height), m.logFollow)
	m.logOffset = offset
	return win
}

// aiServerLogLines 把原始日志折成显示行（时间戳 + 按级别着色）
func aiServerLogLines(width int) []string {
	logs := GetLogs(SourceRaw)
	inner := maxInt(12, width-11)
	out := make([]string, 0, len(logs))
	for _, line := range logs {
		prefix := dimStyle.Render(line.Time.Format("15:04:05") + " ")
		for _, text := range wrapPlain(line.Text, inner) {
			out = append(out, prefix+renderLogLine(LogLine{Level: line.Level, Source: line.Source, Text: text}))
		}
	}
	return out
}

// ==== 入口 ====

// RunAIServer 启动纯 AI 服务模式的控制台（阻塞直到用户退出）。
//
// 与 Run 的区别只在「有哪些屏」：终端准备、事件转发、尺寸轮询与信号处理全部同源，
// 保证这两个模式在同一台终端上的观感与退出行为一致。
func RunAIServer() error {
	model := &aiServerModel{
		streamFollow: true,
		logFollow:    true,
		snap:         GetSnapshot(),
		status:       getAIServerStatus(),
	}

	restore, err := prepareConsole()
	if err != nil {
		return err
	}
	defer restore()

	prog := tea.NewProgram(model,
		tea.WithAltScreen(),
		tea.WithOutput(GetRealStdout()),
		tea.WithInput(resolveInputTarget()),
	)

	// 流式事件订阅：推理增量本身已写进轮次缓冲，这里只需要一个「该重绘了」的信号。
	streamCh, unsub := SubscribeStream()
	defer unsub()

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		dirty := false
		for {
			select {
			case <-streamCh:
				dirty = true
			case <-notifyCh:
				dirty = true
			case <-ticker.C:
				if dirty {
					dirty = false
					prog.Send(notifyMsg{})
				}
			case <-done:
				return
			}
		}
	}()

	if out, ok := GetRealStdout().(*os.File); ok {
		go watchTerminalSize(prog.Send, func() (int, int, bool) { return consoleSize(out) }, done)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		<-sigCh
		prog.Quit()
	}()

	_, err = prog.Run()
	close(done)
	return err
}
