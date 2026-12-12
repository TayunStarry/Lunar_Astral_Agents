package console

import (
	"fmt"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ==== 智能体实况屏 ====

// agentState 智能体实况屏状态（轮次内容实时取自 GetTurns）
type agentState struct {
	offset int
	follow bool
	total  int
	expand bool // 展开全文：思考与输出不再截尾，便于查看模型的完整想法
}

// agentKeys 智能体实况屏键位
func agentKeys(s agentState) []keyHint {
	expand := "展开思考"
	if s.expand {
		expand = "收起思考"
	}
	return []keyHint{
		kh("↑↓", "滚动"),
		kh("t", expand),
		kh("f", "跟随"),
		kh("c", "中断并重试"),
	}
}

// updateAgent 智能体实况屏事件
func (m appModel) updateAgent(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		k := key.String()
		switch k {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			return m, nil
		case "t":
			// 展开/收起思考：内容行数随之变化，回到跟随以显示最新内容
			m.agent.expand = !m.agent.expand
			m.agent.follow = true
			if m.agent.expand {
				m.setNotice("已展开模型思考", false)
			} else {
				m.setNotice("已收起模型思考", false)
			}
			return m, nil
		case "c":
			// 模型崩溃/复读时人工打断：取消进行中的模型请求，基座会在原请求上重新推理。
			roles := interruptModelInference()
			if len(roles) == 0 {
				m.setNotice("当前没有进行中的模型推理（可能正在等待工具执行）", true)
			} else {
				m.setNotice(fmt.Sprintf("已中断「%s」的推理，正在重新执行", strings.Join(roles, "、")), false)
			}
			return m, nil
		}
		if next, follow, ok := scrollKey(m.agent.offset, k, m.agent.total, m.bodyPage(), m.agent.follow); ok {
			m.agent.offset, m.agent.follow = next, follow
			return m, nil
		}
	}
	return m, nil
}

// viewAgent 智能体实况屏渲染：轮次分段（思考暗色 / 输出常色 / 工具调用高亮）。
//
// 宽屏把「实况流」与「状态」分成两栏：左栏只放推理过程，右栏单独汇总轮次、
// 用时统计、工具调用、当前模型与自动滚动；窄屏不强行分栏，状态退回底栏，
// 避免正文被挤成窄条。
func (m appModel) viewAgent() string {
	f := m.frameFor("推理实况", "", agentKeys(m.agent))
	w, h := f.bodySize()

	streamW, railW := agentStreamWidth(w)
	turns := GetTurns()
	inner := maxInt(20, streamW-4)

	// 启动/空闲态：左栏显示一张「开始使用」引导，而不是留一片空白。
	// 右栏仍保留状态与速度指标，页面因此不会因为「还没有调用」而显得空荡。
	if len(turns) == 0 {
		left := centerBlockV(m.agentWelcomeLines(inner), streamW, h)
		body := left
		if railW > 0 {
			rail := m.agentStatusRail(railW, h, turns)
			sep := ruleStyle.Render(" │ ")
			body = make([]string, h)
			for i := 0; i < h; i++ {
				l, r := "", ""
				if i < len(left) {
					l = fitWidth(left[i], streamW)
				} else {
					l = fitWidth("", streamW)
				}
				if i < len(rail) {
					r = fitWidth(rail[i], railW)
				}
				body[i] = l + sep + r
			}
		} else {
			f.status = dimStyle.Render("等待首次推理")
		}
		return f.render(body)
	}

	turnGap, sectionGap := agentGapsFor(h)
	lines := agentTurnLines(turns, inner, m.agent.expand, turnGap, sectionGap)
	m.agent.total = len(lines)

	win, offset, info := windowLines(lines, m.agent.offset, maxInt(1, h), m.agent.follow)
	m.agent.offset = offset

	body := win
	if railW > 0 {
		rail := m.agentStatusRail(railW, h, turns)
		sep := ruleStyle.Render(" │ ")
		body = make([]string, h)
		for i := 0; i < h; i++ {
			l, r := "", ""
			if i < len(win) {
				l = fitWidth(win[i], streamW)
			} else {
				l = fitWidth("", streamW)
			}
			if i < len(rail) {
				r = fitWidth(rail[i], railW)
			}
			body[i] = l + sep + r
		}
	}

	// 分栏时状态已经在右栏，底栏不再重复；单栏时状态必须落在底栏
	if railW == 0 {
		f.status = agentStatusText(turns, info.Total, m.agent.follow)
	}
	return f.render(body)
}

// 实况屏分栏阈值：正文达到此宽度才让出右侧状态栏。
// 数值按「侧栏 + 外框 + 左右两栏都还能读」反推，低于它时单栏更实用。
const (
	agentRailFrom = 84
	agentRailMin  = 24
	agentRailMax  = 32
)

// agentStreamWidth 构造实况屏分栏：返回正文宽度与右侧状态栏宽度（railW=0 表示不分栏）。
// 分栏时中间固定让出 3 列竖分隔，调用方据此保证左右两栏恰好铺满正文宽度。
func agentStreamWidth(bodyW int) (streamW, railW int) {
	if bodyW < agentRailFrom {
		return bodyW, 0
	}
	railW = clampInt(bodyW/3, agentRailMin, agentRailMax)
	streamW = bodyW - railW - 3
	if streamW < 30 {
		return bodyW, 0
	}
	return streamW, railW
}

// agentStatusRail 右侧状态栏：轮次 / 本轮用时 / 平均用时 / 最大用时 /
// 工具调用 / 当前模型 / 自动滚动，并在高度允许时追加「速度与命中」指标。
// 推理实况承担速度、峰值与缓存命中率；运行实况只保留用量与系统参数。
func (m appModel) agentStatusRail(width, height int, turns []*AgentTurn) []string {
	tools := 0
	for _, turn := range turns {
		tools += len(turn.Tools)
	}
	// 「当前模型」只取最近一轮上报的实测模型名：没有上报时明确留空，
	// 不拿角色标签或其他派生值顶替（角色说明的是谁在推理，不是哪个模型在推理）。
	model := "—"
	if n := len(turns); n > 0 && turns[n-1].Model != "" {
		model = turns[n-1].Model
	}

	now := time.Now()
	currentText, currentStyle := "—", dimStyle
	if d, ok := turnActiveElapsed(turns, now); ok {
		currentText, currentStyle = elapsedText(d), durationStyle(d)
	}
	avgText, avgStyle := "—", dimStyle
	maxText, maxStyle := "—", dimStyle
	if avg, max, ok := turnTimingStats(turns); ok {
		avgText, avgStyle = elapsedText(avg), durationStyle(avg)
		maxText, maxStyle = elapsedText(max), durationStyle(max)
	}

	scroll := okStyle.Render("● 启用")
	if !m.agent.follow {
		scroll = warnStyle.Render("‖ 禁用")
	}

	// 标签列宽 10 列：四字标签（8 列）之后留 2 列间隔，标题与数值不再贴在一起。
	// 模型名长度不可控（primary_reasoning 这类标识比数值列宽得多），
	// 因此标签独占一行、名字在下一行按侧栏宽度折行完整显示：
	// 截断成 primary_reaso… 就分不清主模型与轻推理模型了。
	const labelW = 10
	rows := []string{
		sectionRule("状态", width),
		"",
		kvRow("轮次", fmt.Sprintf("%d", len(turns)), labelW),
		statusLabelValue("本轮用时", currentText, currentStyle, labelW),
		statusLabelValue("平均用时", avgText, avgStyle, labelW),
		statusLabelValue("最大用时", maxText, maxStyle, labelW),
		kvRow("工具调用", fmt.Sprintf("%d 次", tools), labelW),
		dimStyle.Render(fitWidth("当前模型", labelW)),
	}
	for _, l := range wrapPlain(model, maxInt(8, width-2)) {
		rows = append(rows, labelStyle.Render("  "+l))
	}

	// 速度与命中率：只在高度足够时插入，优先保证「状态」与「自动滚动」可见。
	// 指标按重要性排序，先显示命中率、输入 / 输出速度与耗时；引擎在位情况与
	// KV 快照的驻留与恢复情况接在后面——预算不够时先被裁掉的就是它们。
	metrics := statsSpeedRailRows(m.stats.snap.Stats)
	if status, ok := getRuntimeStatus(); ok {
		metrics = append(metrics, statsEngineRows(status)...)
	}
	if m.stats.snap.HasKV {
		metrics = append(metrics, statsKVRows(m.stats.snap)...)
	}
	tail := dimStyle.Render(fitWidth("自动滚动", labelW)) + scroll
	if budget := height - len(rows) - 1 - 2; budget >= 3 {
		if budget < len(metrics) {
			metrics = metrics[:budget]
		}
		rows = append(rows, "", sectionRule("速度与命中", width))
		rows = append(rows, statsRailRows(width, metrics, 8)...)
	}
	// 「自动滚动」钉在栏底：指标不多时把剩余高度放在指标与底行之间，
	// 而不是让底行浮在半空、下面再拖一条空白。
	if pad := height - len(rows) - 2; pad > 0 {
		rows = append(rows, make([]string, pad)...)
	}
	return append(rows, "", tail)
}

// durationStyle 用时按档位着色：绿（轻快）/ 蓝（偏慢）/ 黄（明显偏慢）/ 红（过慢）。
func durationStyle(d time.Duration) lipgloss.Style {
	switch {
	case d >= turnDurErr:
		return errStyle
	case d >= turnDurWarn:
		return warnStyle
	case d >= turnDurCool:
		return coolStyle
	default:
		return okStyle
	}
}

// turnActiveElapsed 进行中轮次的已用时长；没有进行中轮次时 ok=false。
func turnActiveElapsed(turns []*AgentTurn, now time.Time) (time.Duration, bool) {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Active {
			return now.Sub(turns[i].StartedAt), true
		}
	}
	return 0, false
}

// turnTimingStats 已完成轮次的平均 / 最大用时；没有已完成轮次时 ok=false。
// 进行中轮次不计入统计：它尚未结束，拿它当样本会持续拉低平均值。
func turnTimingStats(turns []*AgentTurn) (avg, max time.Duration, ok bool) {
	var total time.Duration
	n := 0
	for _, turn := range turns {
		if turn.Active || turn.FinishedAt.IsZero() {
			continue
		}
		d := turn.FinishedAt.Sub(turn.StartedAt)
		if d < 0 {
			d = 0
		}
		total += d
		if d > max {
			max = d
		}
		n++
	}
	if n == 0 {
		return 0, 0, false
	}
	return total / time.Duration(n), max, true
}

// turnTimingText 轮次用时：有进行中轮次时给「本轮」已用时长，
// 否则给最近一轮的「上轮」耗时（两者必须可区分，避免把历史当实时）。
func turnTimingText(turns []*AgentTurn, now time.Time) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Active {
			return "本轮 " + elapsedText(now.Sub(turns[i].StartedAt))
		}
	}
	if n := len(turns); n > 0 {
		t := turns[n-1]
		end := t.FinishedAt
		if end.IsZero() {
			end = now
		}
		return "上轮 " + elapsedText(end.Sub(t.StartedAt))
	}
	return "—"
}

// turnStep 当前步骤：取最近一轮的真实阶段（由流式事件派生）。
func turnStep(turns []*AgentTurn) string {
	if len(turns) == 0 {
		return "空闲"
	}
	if phase := turns[len(turns)-1].Phase; phase != "" {
		return phase
	}
	return "—"
}

// agentStatusText 底栏状态：窄屏（不分栏）时必须用一行讲清「看到哪、在做什么、是否跟随」。
// 这里是分栏状态栏的紧凑退化形态：去掉标签占位与「当前角色」，只保留滚动定位、
// 用时、步骤与跟随；「? 帮助」由底栏键位保证在最前，不会被状态文本挤掉。
func agentStatusText(turns []*AgentTurn, lines int, follow bool) string {
	state := okStyle.Render("● 跟随")
	if !follow {
		state = warnStyle.Render("‖ 暂停")
	}
	compact := fmt.Sprintf("%d轮·%d行·%s %s", len(turns), lines, turnTimingText(turns, time.Now()), turnStep(turns))
	return dimStyle.Render(compact) + "  " + state
}

// agentGapsFor 实况屏留白：轮次之间保留较明显的间隔，轮内（思考 / 工具 / 输出）
// 各留 1 行；内容区越矮越先收起轮内留白，保证窄小终端不会只剩空行。
func agentGapsFor(bodyH int) (turnGap, sectionGap int) {
	switch {
	case bodyH >= 18:
		return 2, 1
	case bodyH >= 12:
		return 1, 1
	case bodyH >= 6:
		return 1, 0
	default:
		return 0, 0
	}
}

// agentLines 构建实况内容行（历史轮次 + 进行中轮次）
//
// 增量推理每秒会上百次追加 token。若每次增量都把全部轮次重新折行，
// 重绘会一直占着事件循环，按键只能排在重绘后面等——绘制期间「界面卡住」
// 就是这条路径。按内容指纹 + 最小间隔复用上次结果，尾部落屏由补刷唤醒。
var agentLinesCache struct {
	mu          sync.Mutex
	lines       []string
	width       int
	expand      bool
	turnGap     int
	sectionGap  int
	fingerprint uint64
	builtAt     time.Time
}

func (m appModel) agentLines(width int, expand bool, turnGap, sectionGap int) []string {
	turns := GetTurns()
	fingerprint := uint64(1469598103934665603)
	mix := func(v int) { fingerprint = (fingerprint ^ uint64(v)) * 1099511628211 }
	for _, t := range turns {
		mix(len(t.Role))
		mix(len(t.Thinking))
		mix(len(t.Content))
		mix(len(t.Tools))
		mix(len(t.Phase))
		if t.Active {
			mix(1)
		}
	}

	c := &agentLinesCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lines != nil && c.width == width && c.expand == expand &&
		c.turnGap == turnGap && c.sectionGap == sectionGap {
		if c.fingerprint == fingerprint {
			return c.lines
		}
		if time.Since(c.builtAt) < logsRebuildMinInterval {
			scheduleLogsRefresh()
			return c.lines
		}
	}

	lines := agentTurnLines(turns, width, expand, turnGap, sectionGap)
	c.lines = lines
	c.width = width
	c.expand = expand
	c.turnGap = turnGap
	c.sectionGap = sectionGap
	c.fingerprint = fingerprint
	c.builtAt = time.Now()
	return lines
}

// agentWelcomeLines 空闲态引导：告诉用户「去哪里发起、这里会看到什么」，
// 并用两张小卡把启动状态与入口一起交代清楚，避免整幅正文只剩一句话。
func (m appModel) agentWelcomeLines(w int) []string {
	blockW := minInt(maxInt(38, w), 64)
	head := []string{
		"",
		selectStyle.Render("✦ 等待第一次推理"),
		"",
		dimStyle.Render("在前端群聊发起一次对话后，"),
		dimStyle.Render("这里会实时显示思考、工具与输出。"),
		"",
	}
	head = padBlockTo(head, blockW)

	if blockW < 56 {
		head = append(head, hintStyle.Render("[2] 共享 · [3] 日志 · [4] 导出"))
		return padBlockTo(head, blockW)
	}

	cardW := (blockW - 3) / 2
	left := panel("快速入口", []string{
		"  " + keyStyle.Render("[2]") + hintStyle.Render(" 交流窗口"),
		"  " + keyStyle.Render("[3]") + hintStyle.Render(" 系统日志"),
		"  " + keyStyle.Render("[4]") + hintStyle.Render(" 数据导出"),
	}, cardW, 5)

	online, known := frontendOnline(statusChat)
	frontText, frontStyle := onlineBadge(online, known)
	shareText, shareStyle := "○ 未启动", warnStyle
	if m.proxy.running {
		shareText, shareStyle = "● 运行中", okStyle
	}
	calls := m.stats.snap.Stats.Calls
	modelText := "等待首次调用"
	if calls > 0 {
		modelText = fmt.Sprintf("已调用 %s 次", thousands(calls))
	}
	rightBody := []string{
		"  " + dimStyle.Render(fitWidth("前端群聊", 10)) + frontStyle.Render(frontText),
		"  " + dimStyle.Render(fitWidth("共享接入", 10)) + shareStyle.Render(shareText),
		"  " + dimStyle.Render(fitWidth("模型", 10)) + valueStyle.Render(modelText),
	}
	right := panel("当前状态", rightBody, blockW-cardW-3, 5)
	head = append(head, zipUneven(left, right, cardW, blockW-cardW-3, blockW)...)
	return head
}

// padBlockTo 把每行补到同一宽度，供 centerBlockV 统一左对齐。
func padBlockTo(lines []string, width int) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		if d := dispWidth(l); d < width {
			l += strings.Repeat(" ", width-d)
		}
		out[i] = l
	}
	return out
}

// agentTurnLines 按给定轮次构建实况内容行（渲染与状态栏共用同一份快照）
func agentTurnLines(turns []*AgentTurn, width int, expand bool, turnGap, sectionGap int) []string {
	var lines []string
	if len(turns) > 0 {
		lines = append(lines, "") // 与标题框线之间留一行呼吸空间
	}
	for i, turn := range turns {
		if i > 0 {
			for n := 0; n < turnGap; n++ {
				lines = append(lines, "")
			}
		}
		lines = append(lines, renderTurnLines(turn, width, expand, sectionGap)...)
	}
	if len(lines) == 0 {
		lines = append(lines,
			"",
			"  "+dimStyle.Render("（等待月华智能体的模型调用）"),
			"  "+dimStyle.Render("在前端群聊发起一次对话，此处会实时显示思考、工具调用与输出。"),
		)
	}
	return lines
}

// 实况屏的行数预算：
//   - 摘要模式：思考与输出各只保留末尾若干行，避免长内容把轮次列表冲散；
//   - 全文模式：不再截尾（仅设一个上限保护帧率），用于查阅模型的完整想法。
const (
	agentThinkSummaryLines = 8
	agentThinkFullLines    = 400
	agentOutputSummary     = 14
	agentOutputFullLines   = 400
)

// renderTurnLines 渲染单轮：头部 + 思考 + 工具调用 + 输出。
//
// expand=false 时思考/输出只保留末尾摘要，并在标题行注明总行数（提示可按 t 展开）；
// expand=true 时输出完整内容，配合屏幕滚动即可通读模型的想法。
// sectionGap 控制轮内各段之间的空行数（0 = 紧凑，1 = 留一行）。
func renderTurnLines(turn *AgentTurn, width int, expand bool, sectionGap int) []string {
	var lines []string

	status := warnStyle.Render("… 进行中")
	if !turn.Active {
		status = okStyle.Render("✓ 完成") + dimStyle.Render(" "+turn.FinishedAt.Format("15:04:05"))
	}
	head := newRow(width, false).
		L(roleStyle.Render("◆ "+turn.Role), "  ", dimStyle.Render(turn.StartedAt.Format("15:04:05"))).
		R(status).
		String()
	lines = append(lines, head)

	// 思考区：暗色，带「思考」标题与行数（不再用 emoji 表达）
	if s := strings.TrimRight(turn.Thinking, "\n"); s != "" {
		full := wrapPlain(s, maxInt(8, width-6))
		shown, hidden := full, 0
		if !expand && len(full) > agentThinkSummaryLines {
			hidden = len(full) - agentThinkSummaryLines
			shown = full[hidden:]
		} else if expand && len(full) > agentThinkFullLines {
			hidden = len(full) - agentThinkFullLines
			shown = full[hidden:]
		}
		lines = appendSectionGap(lines, sectionGap)
		lines = append(lines, thinkLabel(hidden, len(full), expand, width))
		for _, l := range shown {
			lines = append(lines, thinkStyle.Render("  │ "+l))
		}
	}
	// 工具调用
	if len(turn.Tools) > 0 {
		lines = appendSectionGap(lines, sectionGap)
		for _, tool := range turn.Tools {
			for i, l := range wrapPlain(tool, maxInt(8, width-6)) {
				if i == 0 {
					lines = append(lines, valueStyle.Render("  » "+l))
				} else {
					lines = append(lines, valueStyle.Render("    "+l))
				}
			}
		}
	}
	// 输出区：常色，同样支持全文
	if s := strings.TrimRight(turn.Content, "\n"); s != "" {
		full := wrapPlain(s, maxInt(8, width-4))
		shown, hidden := full, 0
		if !expand && len(full) > agentOutputSummary {
			hidden = len(full) - agentOutputSummary
			shown = full[hidden:]
		} else if expand && len(full) > agentOutputFullLines {
			hidden = len(full) - agentOutputFullLines
			shown = full[hidden:]
		}
		lines = appendSectionGap(lines, sectionGap)
		lines = append(lines, outputLabel(hidden, len(full), expand, width))
		for _, l := range shown {
			lines = append(lines, labelStyle.Render("  │ "+l))
		}
	}
	return lines
}

// appendSectionGap 在段与段之间补空行（轮首不加，避免头部上方凭空多一行）
func appendSectionGap(lines []string, gap int) []string {
	for i := 0; i < gap; i++ {
		lines = append(lines, "")
	}
	return lines
}

// thinkLabel 思考区标题：暗色 + 加粗，注明总行数与折叠情况（无 emoji）
func thinkLabel(hidden, total int, expand bool, width int) string {
	label := fmt.Sprintf("  思考 · 共 %d 行", total)
	switch {
	case hidden > 0 && !expand:
		label += fmt.Sprintf(" · 显示末尾 %d 行（t 展开全文）", total-hidden)
	case hidden > 0 && expand:
		label += fmt.Sprintf(" · 过长，仅显示末尾 %d 行", total-hidden)
	}
	return fitWidth(thinkHeadStyle.Render(truncTo(label, width)), width)
}

// outputLabel 输出区标题（同上）
func outputLabel(hidden, total int, expand bool, width int) string {
	label := fmt.Sprintf("  输出 · 共 %d 行", total)
	switch {
	case hidden > 0 && !expand:
		label += fmt.Sprintf(" · 显示末尾 %d 行（t 展开全文）", total-hidden)
	case hidden > 0 && expand:
		label += fmt.Sprintf(" · 过长，仅显示末尾 %d 行", total-hidden)
	}
	return fitWidth(valueStyle.Render(truncTo(label, width)), width)
}
