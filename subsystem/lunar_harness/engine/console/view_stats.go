package console

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ==== 运行状态屏 ====
//
// 这一屏回答「程序此刻是什么状态」，内容分两层：
//   - 顶部「概览」面板：运行时长 / CPU / 内存 / 可用 / Go 堆 / 协程，
//     构建版本放在标题右段（数值网格里放不下完整版本号）；
//   - 下方 2×2 等宽面板：模型计量 | 局域共享 / 桌面操作智能体 | 前端窗口。
//
// 为什么改成等宽网格（实测反馈）：原来左右两栏按 56/43 分配，左栏内容少时
// 底部会空出一大片，且左右分节横线长度不同、表单边框与栏边界也对不上。
// 等宽面板让横线等长、边框对齐，内容少的格子把空白收在框内，两栏始终平衡。
//
// 局域共享曾是独立屏，但它本质是「对外可达性」这一运行状态的一部分：
// 拆开既要求用户来回切屏，也让同一份状态分散在两处。合并后启动、停止、
// 端点调整与扫码接入都与其它状态同屏可见。

// statsWideMin 采用 2×2 面板网格所需的最小内容区宽度（再窄就整列堆叠）。
// 每栏至少 35 列，才能容下「标签 8 + 数值 9 + 单位 7」的计量表。
const statsWideMin = 74

// statsState 运行状态屏状态
type statsState struct {
	snap Snapshot
}

// updateStats 运行状态屏事件：采样刷新、桌面操纵入口、局域共享设置
func (m appModel) updateStats(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case statsTickMsg:
		m.stats.snap = GetSnapshot()
		return m, tickStats()
	case tea.KeyMsg:
		// 桌面操纵任务输入优先：此时所有字符都属于任务文本
		if m.engine.inputMode {
			return m.updateEngine(msg)
		}
		// 局域共享设置聚焦时，字符属于端口输入；Esc 只收起设置，不离开本屏
		if m.proxy.focused {
			return m.updateSharedPanel(msg)
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.screen = screenMenu
			return m, nil
		case "1":
			return m.frontendRelaunch()
		case "p", "P":
			return m, m.enterSharedPanel()
		case "i", "I":
			return m.updateEngine(msg)
		case "x", "X":
			// 桌面操纵运行时 x 是本地「中断 / 强制结束」；空闲时与其他屏一致退出，
			// 否则这里会变成一个按了只提示「未运行」的死键。
			if m.xQuitsOnStats() {
				return m, tea.Quit
			}
			return m.updateEngine(msg)
		}
	}
	return m, nil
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
	return []keyHint{
		kh("1", "重启前端群聊"),
		kh("p", "局域共享"),
		kh("i", "桌面任务"),
		kh("x", xLabel),
		kh("Esc", "返回"),
	}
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

// viewStats 运行状态屏渲染：概览面板 + 等宽 2×2 面板网格（窄屏整列堆叠）。
func (m appModel) viewStats() string {
	f := m.frameFor("运行状态", statsContext(m), statsKeys(m))
	w, h := f.bodySize()

	overviewBody := m.statsOverviewBody(w-4, m.stats.snap)
	// 构建版本放在概览标题右段：它是「本次构建」的标识，不参与数值列宽竞争，
	// 也就不会像放进网格那样被截成 2026.319.1 这种残缺形式。
	note := "构建版本未知"
	if v := m.stats.snap.BuildVersion; v != "" {
		note = "构建 " + v
	}
	overview := titledPanel("概览", note, overviewBody, w, len(overviewBody)+2)

	footer := m.statsFooter(w)
	contentH := maxInt(4, h-len(footer)-len(overview)-1)

	body := append([]string{}, overview...)
	body = append(body, "")

	if w >= statsWideMin {
		body = append(body, m.statsGrid(w, contentH)...)
	} else {
		body = append(body, m.statsStacked(w, contentH)...)
	}
	if len(footer) > 0 {
		body = append(body, footer...)
	}
	return f.render(fitLines(body, h))
}

// statsGrid 2×2 等宽面板：第一行「模型计量 | 局域共享」，第二行「桌面操作智能体 | 前端窗口」。
//
// 每一行的两个面板拉到同一高度，行内高度差表现为框内留白；内容区还有余量时
// 两行各撑开少量行让留白均匀，剩余空白留在页面底部，而不是把面板拉成空壳。
//
// 局域共享的高度先于其它面板确定：二维码行数决定第一行高度，放不下时先降一档呈现
// （紧凑二维码 → 纯文字地址），而不是事后由 panel 把二维码裁掉半截。
func (m appModel) statsGrid(w, h int) []string {
	colW := (w - 3) / 2
	if colW < 24 {
		return m.statsStacked(w, h)
	}

	model := statsModelBody(colW-4, m.stats.snap.Stats)
	desktop := m.desktopOperatorBody(colW - 4)
	front := m.frontendBody(colW - 4)

	row2 := maxInt(len(desktop), len(front)) + 2
	shared, row1 := m.pickShared(colW-4, h, len(model)+2, row2)
	// 有余量时让面板适度撑开（每行最多 4 行）：再多就成大片空框，
	// 剩下的留白留在页面底部，而不是把两个面板拉成空壳。
	if extra := h - row1 - row2 - 1; extra > 0 {
		add := minInt(extra, 4)
		row1 += add
		extra -= add
		row2 += minInt(extra, 4)
	}
	// 高度不足时先压第二行、再压第一行，保证两行都留得下标题与边框
	if row1+row2+1 > h {
		row2 = maxInt(4, h-row1-1)
	}
	if row1+row2+1 > h {
		row1 = maxInt(4, h-row2-1)
	}

	top := zipPanels(
		panel("模型计量", model, colW, row1),
		panel("局域共享", shared, colW, row1),
		colW, w,
	)
	bottom := zipPanels(
		panel(agentinfo.NameDesktopOperator+"智能体", desktop, colW, row2),
		panel("前端窗口", front, colW, row2),
		colW, w,
	)
	return append(append(top, ""), bottom...)
}

// pickShared 在高度预算内挑最完整的局域共享呈现：
// 第一行至少要容下模型计量（topMin），底部至少要容下第二行（bottomMin），
// 剩下的才是二维码可用的空间；全部候选都放不下时回落到最紧凑的一种。
//
// 两轮筛选：对每种呈现先按第二行自然高度试排，放不下再把第二行压到最小可见高度
// （4 行，仍能显示状态与前端在线），把空间让给二维码——二维码被裁掉就彻底失效，
// 而第二行压到两行内容仍保留关键信息。
func (m appModel) pickShared(w, h, topMin, bottomMin int) ([]string, int) {
	variants := m.sharedPanels(w)
	for _, body := range variants {
		row := maxInt(topMin, len(body)+2)
		for _, reserve := range []int{bottomMin, 4} {
			if row+maxInt(4, reserve)+1 <= h {
				return body, row
			}
		}
	}
	last := variants[len(variants)-1]
	return last, maxInt(topMin, len(last)+2)
}

// statsStacked 窄屏整列堆叠：局域共享与前端窗口优先，桌面任务与计量随后。
//
// 局域共享按可用高度降档：整列放不下时先收紧二维码，避免它被 fitLines 裁掉底部；
// 仍放不下则整块隐藏优先级最低的面板并在末尾说明，而不是把某个面板从中间截断。
func (m appModel) statsStacked(w, h int) []string {
	front := m.frontendBody(w - 4)
	desktop := m.desktopOperatorBody(w - 4)
	model := statsModelBody(w-4, m.stats.snap.Stats)

	var fallback []string
	for _, shared := range m.sharedPanels(w - 4) {
		lines, hidden := stackPanels(w, h, shared, front, desktop, model)
		if len(hidden) == 0 {
			return fitLines(lines, h)
		}
		// 最完整的排版优先：只要局域共享本身放得下，就保留它，让低优先级面板让位
		if fallback == nil && len(shared)+2 <= h {
			fallback = lines
		}
	}
	if fallback != nil {
		return fitLines(fallback, h)
	}
	return []string{"  " + dimStyle.Render("终端高度不足，请放大窗口查看运行状态")}
}

// stackPanels 单列拼接四块面板，返回实际渲染行与因高度不足被整块隐藏的面板名。
func stackPanels(w, h int, shared, front, desktop, model []string) ([]string, []string) {
	blocks := []struct {
		title string
		body  []string
	}{
		{"局域共享", shared},
		{"前端窗口", front},
		{agentinfo.NameDesktopOperator + "智能体", desktop},
		{"模型计量", model},
	}
	var lines, hidden []string
	for i, b := range blocks {
		block := panel(b.title, b.body, w, len(b.body)+2)
		need := len(block)
		if i > 0 {
			need++
		}
		if len(lines)+need > h {
			for _, rest := range blocks[i:] {
				hidden = append(hidden, rest.title)
			}
			break
		}
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, block...)
	}
	if len(hidden) > 0 && len(lines) < h {
		lines = append(lines, "  "+dimStyle.Render("终端高度不足，已隐藏："+strings.Join(hidden, " / ")))
	}
	return lines, hidden
}

// zipPanels 把左右两块等宽面板按行拼成两栏，栏间距吸收总宽的奇数余量。
func zipPanels(left, right []string, colW, total int) []string {
	gap := strings.Repeat(" ", maxInt(1, total-2*colW))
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
		out = append(out, fitWidth(l, colW)+gap+fitWidth(r, colW))
	}
	return out
}

// statsFooter 底部：仅在需要输入或需要回显操作结果时出现。
//
// 空闲状态不再重复「按 i 启动 / 按 x 中断」：底部键位栏已经写明 i / x，
// 再写一遍只会挤占内容区高度（用户实测反馈的「赘述」）。
func (m appModel) statsFooter(w int) []string {
	if !m.engine.inputMode && m.engine.msg == "" {
		return nil
	}
	const labelW = 12
	var body []string
	switch {
	case m.engine.inputMode:
		body = append(body, fieldRow("任务要求", m.engine.input, true, labelW))
	case m.engine.err:
		body = append(body, "  "+errStyle.Render("✗ "+m.engine.msg))
	default:
		body = append(body, "  "+okStyle.Render("✓ "+m.engine.msg))
	}
	return append([]string{""}, panel("桌面任务", body, w, len(body)+2)...)
}
