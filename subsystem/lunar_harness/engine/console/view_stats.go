package console

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ==== 运行实况屏 ====
//
// 这一屏只回答「程序用了多少资源、现在在做什么」：系统参数与调用用量并排，
// 中间一条活动摘要（创作 + 生活），底部通栏桌面操作。速度、峰值、缓存命中与
// 最近一次调用的代价都在「推理实况」。
// 宽屏仪表盘；窄屏按「系统参数 → 调用用量 → 活动 → 桌面操作」整列堆叠。

// statsWideMin 采用仪表盘版式所需的最小内容区宽度；再窄时整列堆叠。
const statsWideMin = 68

// statsState 运行实况屏状态
type statsState struct {
	snap   Snapshot
	scroll int // 整页纵向滚动偏移
}

// updateStats 运行实况屏事件：桌面操纵入口与整页滚动
func (m appModel) updateStats(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case statsTickMsg:
		m.stats.snap = GetSnapshot()
		return m, tickStats()
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		// 桌面操作：密钥输入优先，此时所有字符都属于密钥
		if m.engine.keyMode {
			return m.updateEngine(msg)
		}
		switch msg.String() {
		case "p", "P":
			return m, m.enterScreen(screenShared)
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
			// 桌面操纵运行时 x 是本地「中断 / 强制结束」；空闲时与其他屏一致退出。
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
	_, h := m.frameFor("运行实况", "", nil).bodySize()
	return maxInt(3, h/2)
}

// statsViewport 当前屏正文可见高度。
func (m appModel) statsViewport() (int, int) {
	return m.frameFor("运行实况", "", nil).bodySize()
}

// statsScrollMax 整页滚动的最大偏移；内容不超过一屏时为 0。
func (m appModel) statsScrollMax() int {
	w, h := m.statsViewport()
	return maxInt(0, len(m.statsContent(w, h))-h)
}

// xQuitsOnStats 运行实况屏的 x 是否应走全局退出：
// 只有宿主已接入且桌面操纵确实在运行时，才保留本地中断语义。
func (m appModel) xQuitsOnStats() bool {
	status, wired := getDesktopOperatorStatus()
	return !wired || !status.Running
}

// statsKeys 运行实况屏键位：随「密钥输入 / 桌面操纵运行」变化
func statsKeys(m appModel) []keyHint {
	if m.engine.keyMode {
		return []keyHint{kh("Enter", "解锁桌面操作"), kh("Esc", "取消输入")}
	}
	xLabel := "退出"
	if status, wired := getDesktopOperatorStatus(); wired && status.Running {
		xLabel = "中断"
		if status.Stopping {
			xLabel = "强制结束"
		}
	}
	keys := []keyHint{
		kh("p", "交流窗口"),
	}
	if m.statsScrollMax() > 0 {
		keys = append(keys, kh("↑/↓", "滚动"))
	}
	keys = append(keys, kh("i", "输入桌面密钥"))
	if state, wired := getDesktopKeyState(); wired && state.Unlocked {
		keys = append(keys, kh("l", "上锁"))
	}
	return append(keys, kh("x", xLabel))
}

// statsContext 标题栏上下文：一眼看到调用规模，细节留在「调用用量」面板。
func statsContext(m appModel) string {
	stats := m.stats.snap.Stats
	if stats.Calls <= 0 && stats.UnmeteredCalls <= 0 {
		return "尚无模型调用"
	}
	return fmt.Sprintf("调用 %s 次", thousands(stats.Calls))
}

// viewStats 运行实况屏渲染：内容比视口矮时整体垂直居中，超出视口时整体滚动。
func (m appModel) viewStats() string {
	f := m.frameFor("运行实况", statsContext(m), statsKeys(m))
	w, h := f.bodySize()

	full := m.statsContent(w, h)
	if len(full) < h {
		full = centerBlockV(full, w, h)
	}
	maxOffset := maxInt(0, len(full)-h)
	offset := clampInt(m.stats.scroll, 0, maxOffset)
	visible := full
	if offset > 0 {
		visible = full[offset:]
	}
	return f.render(fitLines(visible, h))
}

// statsContent 运行实况整页内容：系统参数 / 调用用量 / 活动 / 桌面操作。
func (m appModel) statsContent(w, h int) []string {
	if w >= statsWideMin {
		return m.statsDashboard(w, h)
	}
	return m.statsStacked(w, h)
}

// statsDashboard 仪表盘式双列：上排系统 + 用量，中排一条活动摘要，底部通栏桌面操作。
//
// 比「左整列 / 右三段」更能利用横向空间：两张主面板等高分走，活动与桌面操作横跨
// 整幅，避免某一列只剩一行动作、另一列却堆到框外。
func (m appModel) statsDashboard(w, avail int) []string {
	leftW := clampInt(w*43/100, 32, 54)
	rightW := w - leftW - 3
	if rightW < 30 {
		return m.statsStacked(w, avail)
	}

	topH := clampInt(avail*34/100, 9, 14)
	if topH > avail-8 {
		topH = maxInt(8, avail-8)
	}
	system := statsSystemBody(leftW-4, m.stats.snap)
	usage := statsUsageBody(rightW-4, m.stats.snap, topH-2)
	top := zipUneven(
		panel("系统参数", system, leftW, topH),
		panel("调用用量", usage, rightW, topH),
		leftW, rightW, w,
	)

	var lines []string
	lines = append(lines, top...)

	if avail >= 27 {
		midH := clampInt(avail*16/100, 5, 7)
		lines = append(lines, "")
		lines = append(lines, panel("活动", m.statsActivityBody(w-4, midH-2), w, midH)...)
	} else {
		lines = append(lines, "")
		lines = append(lines, panel("活动", []string{m.statsActivityLine(w - 4)}, w, 3)...)
	}

	// 智能体命中：人格自己那一跳与全体命中并排解释，按输入 token 降序展开。
	// 内容可能超过一屏，由 viewStats 的整页滚动承接。
	if agent := statsAgentBody(w-4, m.stats.snap.Stats); len(agent) > 0 {
		lines = append(lines, "")
		lines = append(lines, panel("智能体命中", agent, w, len(agent)+2)...)
	}

	bottomBudget := avail - len(lines) - 1
	if bottomBudget < 5 {
		bottomBudget = 5
	}
	bottomH := clampInt(bottomBudget, 5, 12)
	desktop := m.desktopPanelBody(w-4, bottomH-2)
	lines = append(lines, "")
	lines = append(lines, panel("桌面操作", desktop, w, bottomH)...)
	return lines
}

// statsActivityLine 活动摘要：创作进度 + 生活动态，一行讲清「后台在做什么、生活侧刚做了什么」。
//
// 缓存与 token 明细不在这里：本面板回答的是「正在发生什么」，
// 缓存命中与最近一次调用的代价属于「调用用量」与「推理实况」。
func (m appModel) statsActivityLine(w int) string {
	left := "  创作  " + valueStyle.Render(m.statsProgressLine())
	right := "生活  " + m.statsLifeLine()
	return newRow(maxInt(10, w), false).L(left).R(dimStyle.Render(right)).String()
}

// statsActivityBody 活动面板内容：创作进度与生活动态，各占一行。
func (m appModel) statsActivityBody(w, h int) []string {
	lines := []string{
		"  创作  " + valueStyle.Render(m.statsProgressLine()),
		"  生活  " + dimStyle.Render(m.statsLifeLine()),
	}
	return fitLines(lines, h)
}

// statsProgressLine 当前最靠前的后台任务摘要；没有任务时给出明确空态。
func (m appModel) statsProgressLine() string {
	if e, ok := firstProgress(); ok {
		label := e.Label
		if e.Stage != "" {
			label += " · " + progressStageLabel(e.Stage)
		}
		return fmt.Sprintf("%s %d%%", label, e.Percent)
	}
	return "暂无任务"
}

// statsLifeLine 生活侧最近做了什么（含完全不调模型的纯空闲活动）。
func (m appModel) statsLifeLine() string {
	return lifeStatusLine()
}

// statsStacked 窄屏整列堆叠：系统参数 → 调用用量 → 活动 → 桌面操作。
// 只保留必要留白，放不下由外层滚动。
func (m appModel) statsStacked(w, avail int) []string {
	system := statsSystemBody(w-4, m.stats.snap)
	usage := statsUsageBody(w-4, m.stats.snap, 0)
	activity := m.statsActivityBody(w-4, 2)
	agent := statsAgentBody(w-4, m.stats.snap.Stats)

	natural := m.desktopPanelBody(w-4, 0)
	naturalH := maxInt(5, len(natural)+2)
	fixed := (len(system) + 2) + (len(usage) + 2) + (len(activity) + 2) + 3
	if len(agent) > 0 {
		fixed += len(agent) + 2 + 1
	}
	budget := avail - fixed
	desktopH := clampInt(budget, 5, minInt(12, naturalH))
	desktop := m.desktopPanelBody(w-4, desktopH-2)

	blocks := []struct {
		title string
		body  []string
	}{
		{"系统参数", system},
		{"调用用量", usage},
		{"活动", activity},
	}
	if len(agent) > 0 {
		blocks = append(blocks, struct {
			title string
			body  []string
		}{"智能体命中", agent})
	}
	blocks = append(blocks, struct {
		title string
		body  []string
	}{"桌面操作", desktop})

	var lines []string
	for _, block := range blocks {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, panel(block.title, block.body, w, len(block.body)+2)...)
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
