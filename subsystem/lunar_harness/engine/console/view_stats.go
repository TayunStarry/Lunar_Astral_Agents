package console

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ==== 运行状态屏 ====
//
// 这一屏回答「程序此刻是什么状态」。版式按实测反馈固定为三块：
//   - 顶部「概览」通栏：运行时长 / CPU / 内存 / 可用 / Go 堆 / 协程；
//   - 左侧「模型计量」整列；
//   - 右侧自上而下：局域共享（文本信息 + 二维码 + 前端存活/重启）→
//     创作进度显示（音乐 / 演绎 / 观影 / 绘图统一入口）→ 桌面操作（含输入框）。
//
// 这样排的理由：模型计量是纵向长表，放左侧才不会把右侧的二维码挤成一条；
// 进度与桌面操作都是「当前正在发生的事」，必须和局域共享同列连续阅读，
// 不再出现「进度在系统日志、状态在运行状态」这种东一块西一口的分裂。
//
// 局域共享曾是独立屏，但它本质是「对外可达性」这一运行状态的一部分：
// 拆开既要求用户来回切屏，也让同一份状态分散在两处。合并后启动、停止、
// 端点调整与扫码接入都与其它状态同屏可见。

// statsWideMin 采用「左计量 + 右三块」双列版式所需的最小内容区宽度。
// 再窄时右侧的二维码会被压到无法扫描，因此整列堆叠。
const statsWideMin = 86

// statsState 运行状态屏状态
type statsState struct {
	snap   Snapshot
	scroll int // 整页纵向滚动偏移：二维码优先完整显示，放不下时滚动整页
}

// updateStats 运行状态屏事件：采样刷新、桌面操纵入口、局域共享设置
func (m appModel) updateStats(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case statsTickMsg:
		m.stats.snap = GetSnapshot()
		return m, tickStats()
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		// 桌面操纵任务输入优先：此时所有字符都属于任务文本
		if m.engine.inputMode {
			return m.updateEngine(msg)
		}
		// 局域共享设置聚焦时，字符属于端口输入；Esc 只收起设置，不离开本屏
		if m.proxy.focused {
			return m.updateSharedPanel(msg)
		}
		switch msg.String() {
		case "esc":
			m.screen = screenMenu
			return m, nil
		case "1":
			return m.frontendRelaunch()
		case "p", "P":
			return m, m.enterSharedPanel()
		case "i", "I":
			return m.updateEngine(msg)
		case "up", "k", "K":
			m.stats.scroll--
		case "down", "j", "J":
			m.stats.scroll++
		case "pgup", "ctrl+u":
			m.stats.scroll -= m.statsPageStep()
		case "pgdown", "ctrl+d", " ":
			m.stats.scroll += m.statsPageStep()
		case "home", "g":
			m.stats.scroll = 0
		case "end", "G":
			m.stats.scroll = m.statsScrollMax()
		case "x", "X":
			// 桌面操纵运行时 x 是本地「中断 / 强制结束」；空闲时与其他屏一致退出，
			// 否则这里会变成一个按了只提示「未运行」的死键。
			if m.xQuitsOnStats() {
				return m, tea.Quit
			}
			return m.updateEngine(msg)
		}
		m.stats.scroll = clampInt(m.stats.scroll, 0, m.statsScrollMax())
		return m, nil
	}
	return m, nil
}

// statsPageStep 翻页步长：半屏，避免整屏跳过后失去上下文。
func (m appModel) statsPageStep() int {
	_, h := m.frameFor("运行状态", "", nil).bodySize()
	return maxInt(3, h/2)
}

// statsViewport 当前屏正文可见高度。
func (m appModel) statsViewport() (int, int) {
	return m.frameFor("运行状态", "", nil).bodySize()
}

// statsScrollMax 整页滚动的最大偏移；内容不超过一屏时为 0。
func (m appModel) statsScrollMax() int {
	w, h := m.statsViewport()
	return maxInt(0, len(m.statsContent(w, h))-h)
}

// xQuitsOnStats 运行状态屏的 x 是否应走全局退出：
// 只有宿主已接入且桌面操纵确实在运行时，才保留本地中断语义。
func (m appModel) xQuitsOnStats() bool {
	status, wired := getDesktopOperatorStatus()
	return !wired || !status.Running
}

// statsKeys 运行状态屏键位：随「任务输入 / 局域共享聚焦 / 桌面操纵运行」变化
func statsKeys(m appModel) []keyHint {
	if m.engine.inputMode {
		return []keyHint{kh("Enter", "启动"+agentinfo.NameDesktopOperator), kh("Esc", "取消输入")}
	}
	if m.proxy.focused {
		if m.proxy.running {
			return []keyHint{kh("Enter", "停止共享"), kh("Esc", "收起设置")}
		}
		if m.proxy.stopping {
			return []keyHint{kh("Esc", "收起设置")}
		}
		return []keyHint{
			kh("↑/↓ Tab", "切换输入框 / 绑定 IP"),
			kh("Enter", "启动共享"),
			kh("Esc", "收起设置"),
		}
	}
	xLabel := "退出"
	if status, wired := getDesktopOperatorStatus(); wired && status.Running {
		xLabel = "中断"
		if status.Stopping {
			xLabel = "强制结束"
		}
	}
	keys := []keyHint{
		kh("1", "重启前端群聊"),
		kh("p", "局域共享"),
	}
	if m.statsScrollMax() > 0 {
		keys = append(keys, kh("↑/↓", "滚动"))
	}
	return append(keys,
		kh("i", "桌面操作"),
		kh("x", xLabel),
		kh("Esc", "返回"),
	)
}

// statsContext 标题栏上下文：只在局域共享有明确状态时占用
func statsContext(m appModel) string {
	switch {
	case m.proxy.stopping:
		return "局域共享 · 停止中"
	case m.proxy.running:
		return "局域共享 · " + m.proxy.info.IP + ":" + strconv.Itoa(m.proxy.info.ProxyPort)
	case m.proxy.focused:
		return "正在设置局域共享"
	}
	return ""
}

// viewStats 运行状态屏渲染：整页内容按自然高度排，超出视口时整体滚动。
// 二维码属于首屏内容，窗口再矮也不会被裁掉，只是下面的进度/桌面操作需要滚动查看。
func (m appModel) viewStats() string {
	f := m.frameFor("运行状态", statsContext(m), statsKeys(m))
	w, h := f.bodySize()

	full := m.statsContent(w, h)
	maxOffset := maxInt(0, len(full)-h)
	offset := clampInt(m.stats.scroll, 0, maxOffset)
	visible := full
	if offset > 0 {
		visible = full[offset:]
	}
	return f.render(fitLines(visible, h))
}

// statsContent 运行状态整页内容（未裁剪）：概览通栏 + 模型计量 / 局域共享与进度。
func (m appModel) statsContent(w, h int) []string {
	overviewBody := m.statsOverviewBody(w-4, m.stats.snap)
	note := "构建版本未知"
	if v := m.stats.snap.BuildVersion; v != "" {
		note = "构建 " + v
	}
	overview := titledPanel("概览", note, overviewBody, w, len(overviewBody)+2)

	body := append([]string{}, overview...)
	body = append(body, "")
	avail := h - len(overview) - 1
	if w >= statsWideMin {
		body = append(body, m.statsColumns(w, avail)...)
	} else {
		body = append(body, m.statsStacked(w, avail)...)
	}
	return body
}

// statsColumns 双列版式：左「模型计量」整列，右「局域共享 → 进度 → 桌面操作」。
// 桌面操作优先被压缩；仍放不下时由整页滚动解决。
func (m appModel) statsColumns(w, avail int) []string {
	leftW := clampInt(w*34/100, 28, 48)
	rightW := w - leftW - 3
	if rightW < 52 {
		return m.statsStacked(w, avail)
	}
	model := statsModelBody(leftW-4, m.stats.snap.Stats)
	right := m.statsRightColumn(rightW, avail)
	if len(right) == 0 {
		return m.statsStacked(w, avail)
	}
	left := panel("模型计量", model, leftW, len(right))
	return zipUneven(left, right, leftW, rightW, w)
}

// statsRightColumn 右侧三段：局域共享（文本左 / 二维码右）/ 创作进度 / 桌面操作。
// 桌面操作优先被压缩，最低只留底部输入框；仍放不下时整页滚动。
func (m appModel) statsRightColumn(w, avail int) []string {
	shared := m.sharedControlBody(w - 4)
	sharedH := len(shared) + 2

	progress := taskProgressBody(w-4, 4)
	progressH := maxInt(3, len(progress)+2)

	natural := m.desktopPanelBody(w-4, 0)
	naturalH := maxInt(5, len(natural)+2)
	budget := avail - sharedH - progressH - 2
	desktopH := clampInt(budget, 5, naturalH)
	desktop := m.desktopPanelBody(w-4, desktopH-2)

	var out []string
	// 二维码提示放在面板标题右段，不占内容行；未运行时不显示以免误导。
	qrNote := ""
	if m.proxy.running && m.proxy.qrText != "" {
		qrNote = "扫码接入"
	}
	out = append(out, titledPanel("局域共享", qrNote, shared, w, sharedH)...)
	out = append(out, "")
	out = append(out, panel("创作进度", progress, w, progressH)...)
	out = append(out, "")
	out = append(out, panel("桌面操作", desktop, w, desktopH)...)
	return out
}

// statsStacked 窄屏整列堆叠：概览之后按「共享 → 进度 → 桌面操作 → 模型计量」。
// 不做隐藏，整页自然高度，放不下由外层滚动。
func (m appModel) statsStacked(w, avail int) []string {
	shared := m.sharedControlBody(w - 4)
	progress := taskProgressBody(w-4, 3)
	model := statsModelBody(w-4, m.stats.snap.Stats)

	natural := m.desktopPanelBody(w-4, 0)
	naturalH := maxInt(5, len(natural)+2)
	budget := avail - (len(shared) + 2) - (len(progress) + 2) - (len(model) + 2) - 3
	desktopH := clampInt(budget, 5, naturalH)
	desktop := m.desktopPanelBody(w-4, desktopH-2)

	qrNote := ""
	if m.proxy.running && m.proxy.qrText != "" {
		qrNote = "扫码接入"
	}
	var lines []string
	for _, block := range []struct {
		title string
		note  string
		body  []string
	}{
		{"局域共享", qrNote, shared},
		{"创作进度", "", progress},
		{"桌面操作", "", desktop},
		{"模型计量", "", model},
	} {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, titledPanel(block.title, block.note, block.body, w, len(block.body)+2)...)
	}
	return lines
}

// zipPanels 把两块等宽面板按行拼成两栏（商品/进度等对称场景）。
func zipPanels(left, right []string, colW, total int) []string {
	return zipUneven(left, right, colW, colW, total)
}

// zipUneven 左右不等宽拼栏：右侧面板必须按自己的宽度裁剪，
// 否则边框会越出终端（实测表现为右侧内容被终端省略号截断）。
func zipUneven(left, right []string, leftW, rightW, total int) []string {
	gap := total - leftW - rightW
	if gap < 1 {
		gap = 1
	}
	n := maxInt(len(left), len(right))
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out = append(out, fitWidth(l, leftW)+strings.Repeat(" ", gap)+fitWidth(r, rightW))
	}
	return out
}
