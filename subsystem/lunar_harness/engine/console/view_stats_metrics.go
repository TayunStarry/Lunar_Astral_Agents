package console

// view_stats_metrics.go 「运行实况」与「推理实况」的指标渲染（纯渲染，无状态）。
//
// 排版约定（按实测反馈重排）：
//   - 标签列定宽、数值列右对齐、单位独立成列，上下行的位数与单位天然成列；
//   - 同一列内按重要性自上而下：进程健康度 → 调用规模 → 输入 / 输出明细 → 构建版本，
//     分组之间留一空行，既不另起通栏，也不让同类数值分散在两条横栏里；
//   - 颜色只表达三类语义：valueStyle（青）= 当前有效的主数值；dimStyle（灰）= 单位、
//     标签与过程量（保存、淘汰、未命中这类「计数」不算异常）；warnStyle（橙）= 真正的
//     放弃与降级（前缀过短、超预算）；errStyle（红）只留给错误。

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// statsSystemRow 系统参数表的一行：标签 / 数值 / 单位，数值自带语义色。
type statsSystemRow struct {
	label string
	value string
	unit  string
	style lipgloss.Style
}

// statsProcessRows 进程健康度：运行时长、CPU、内存占用与余量、Go 堆、协程数。
func statsProcessRows(s Snapshot) []statsSystemRow {
	return []statsSystemRow{
		{"运行", formatDuration(s.Uptime), "", valueStyle},
		{"CPU", fmt.Sprintf("%.1f", s.CPUPercent), "%", highBadStyle(s.CPUPercent, 50, 80)},
		{"内存", fmt.Sprintf("%.0f", s.WorkingSetMB), "MB", valueStyle},
		{"可用", fmt.Sprintf("%.0f", s.SysAvailMB), "MB", lowBadStyle(s.SysAvailMB, 2048, 512)},
		{"Go 堆", fmt.Sprintf("%.1f", s.HeapMB), "MB", valueStyle},
		{"协程", strconv.Itoa(s.Goroutines), "", valueStyle},
	}
}

// statsUsageRows 「运行实况」的调用用量：次数 / 平均消耗 / 输入与输出总量。
// 这里回答「用了多少」；速度、峰值与命中率属于「推理实况」。
//
// 「未报用量」只在该情况真实发生时才占一行：它表示模型没有回传 token usage，
// 只计调用次数，不摊进 token / 速度 / 命中率；为 0 时不占版面。
func statsUsageRows(stats ModelCallStats) []statsSystemRow {
	rows := []statsSystemRow{
		{"调用次数", thousands(stats.Calls), "次", valueStyle},
	}
	if stats.UnmeteredCalls > 0 {
		rows = append(rows, statsSystemRow{"未报用量", thousands(stats.UnmeteredCalls), "次", dimStyle})
	}
	return append(rows,
		statsSystemRow{"调用总量", thousands(stats.Total()), "token", valueStyle},
		statsSystemRow{"平均消耗", fmt.Sprintf("%.0f", stats.AvgPerCall()), "token", valueStyle},
		statsSystemRow{"总输入量", thousands(stats.PromptTokens), "token", valueStyle},
		statsSystemRow{"缓存命中", thousands(stats.CachedPromptTokens), "token", valueStyle},
		statsSystemRow{"总输出量", thousands(stats.CompletionTokens), "token", valueStyle},
	)
}

// statsSpeedRows 「推理实况」的速度与命中率：命中率、输入 / 输出速度、
// 峰值与均值、预填充 / 生成耗时、最近一次调用。这里回答「跑得多快、
// 缓存是否命中、上一次花了多少」。
func statsSpeedRows(stats ModelCallStats) []statsSystemRow {
	rows := []statsSystemRow{
		{"命中率", fmt.Sprintf("%.1f", stats.CacheHitRate()*100), "%", valueStyle},
	}
	if persona, ok := personaUsage(stats); ok {
		rows = append(rows, statsSystemRow{
			"人格命中", fmt.Sprintf("%.1f", persona.CacheHitRate()*100), "%", valueStyle,
		})
	}
	return append(append(rows,
		statsSystemRow{"输入速度", fmt.Sprintf("%.1f", stats.InputSpeedTokensPerSec()), "token/s", valueStyle},
		statsSystemRow{"输出速度", fmt.Sprintf("%.1f", stats.SpeedTokensPerSec()), "token/s", valueStyle},
		statsSystemRow{"预填充耗时", elapsedText(time.Duration(stats.PromptNanos)), "", valueStyle},
		statsSystemRow{"生成耗时", elapsedText(time.Duration(stats.GenerationNanos)), "", valueStyle},
		statsSystemRow{"峰值输入", thousands(stats.MaxPromptTokens), "token", valueStyle},
		statsSystemRow{"峰值输出", thousands(stats.MaxCompletionTokens), "token", valueStyle},
		statsSystemRow{"平均输入", fmt.Sprintf("%.0f", stats.AvgContext()), "token", valueStyle},
		statsSystemRow{"平均输出", fmt.Sprintf("%.0f", stats.AvgCompletionPerCall()), "token", valueStyle},
	), statsRecentRows(stats, false)...)
}

// statsSpeedRailRows 推理实况右栏的紧凑版速度指标：数值改用 k/M 缩写，
// 保证 20-28 列的窄栏也能完整显示「标签 + 数值」。
func statsSpeedRailRows(stats ModelCallStats) []statsSystemRow {
	rows := []statsSystemRow{
		{"命中率", fmt.Sprintf("%.1f", stats.CacheHitRate()*100), "%", valueStyle},
	}
	if persona, ok := personaUsage(stats); ok {
		rows = append(rows, statsSystemRow{
			"人格命中", fmt.Sprintf("%.1f", persona.CacheHitRate()*100), "%", valueStyle,
		})
	}
	return append(append(rows,
		statsSystemRow{"输入速度", compactSpeed(stats.InputSpeedTokensPerSec()), "t/s", valueStyle},
		statsSystemRow{"输出速度", compactSpeed(stats.SpeedTokensPerSec()), "t/s", valueStyle},
		statsSystemRow{"预填充", elapsedText(time.Duration(stats.PromptNanos)), "", valueStyle},
		statsSystemRow{"生成", elapsedText(time.Duration(stats.GenerationNanos)), "", valueStyle},
		statsSystemRow{"峰值输入", compactTokens(stats.MaxPromptTokens), "", dimStyle},
		statsSystemRow{"峰值输出", compactTokens(stats.MaxCompletionTokens), "", dimStyle},
		statsSystemRow{"平均输入", compactTokens(int64(stats.AvgContext())), "", dimStyle},
		statsSystemRow{"平均输出", compactTokens(int64(stats.AvgCompletionPerCall())), "", dimStyle},
	), statsRecentRows(stats, true)...)
}

// statsRecentRows 最近一次调用的时间与输出量：属于「推理实况」的单次观测，
// 不放在「活动」面板里干扰「正在做什么」。
//
// 没有任何调用时给一行明确的空态，而不是留两行占位。
func statsRecentRows(stats ModelCallStats, compact bool) []statsSystemRow {
	if stats.LastCallAt.IsZero() {
		if stats.Calls > 0 || stats.UnmeteredCalls > 0 {
			return []statsSystemRow{{"最近调用", "无完成时间", "", dimStyle}}
		}
		return []statsSystemRow{{"最近调用", "尚无", "", dimStyle}}
	}
	completion := thousands(stats.LastCompletion)
	unit := "token"
	if compact {
		completion = compactTokens(stats.LastCompletion)
		unit = "t"
	}
	return []statsSystemRow{
		{"最近调用", recencyText(stats.LastCallAt), "", dimStyle},
		{"最近输出", completion, unit, dimStyle},
	}
}

// recencyText 距上次调用的口语写法。
func recencyText(at time.Time) string {
	ago := time.Since(at)
	if ago < 0 {
		ago = 0
	}
	if ago < time.Second {
		return "刚刚"
	}
	return elapsedText(ago) + " 前"
}

// statsEngineRows 统一推理运行时的在位情况：引擎是否就绪、选定的推理后端、
// 槽位在全量槽位中的在位数量。
//
// 槽位不逐个列行：指标区高度有限，逐个列出会把速度与命中率挤出可视区；
// 需要精确到「哪个槽位装了什么模型」时以「模型清单」端点为准。
func statsEngineRows(status RuntimeStatus) []statsSystemRow {
	state, style := "未就绪", warnStyle
	if status.Enabled {
		state, style = "就绪", okStyle
	}
	rows := []statsSystemRow{{"引擎", state, "", style}}
	if status.Backend != "" {
		rows = append(rows, statsSystemRow{"推理后端", strings.ToUpper(status.Backend), "", valueStyle})
	}
	if len(status.Slots) > 0 {
		loaded := 0
		for _, slot := range status.Slots {
			if slot.Loaded {
				loaded++
			}
		}
		rows = append(rows, statsSystemRow{"在位槽位", fmt.Sprintf("%d/%d", loaded, len(status.Slots)), "", valueStyle})
	}
	return rows
}

// statsKVRows 引擎 KV 前缀缓存的运行状态：驻留了几份、恢复了几次、
// 有多少次白白放弃。「存了但没恢复过」与「恢复过但总超预算」在这里一眼分开。
func statsKVRows(s Snapshot) []statsSystemRow {
	kv := s.KV
	rows := []statsSystemRow{
		{"驻留快照", fmt.Sprintf("%d", kv.Entries), "份", valueStyle},
		{"驻留体积", fmt.Sprintf("%.0f", kv.ResidentMB), "MiB", valueStyle},
		{"恢复成功", thousands(kv.Restored), "次", valueStyle},
		{"现场命中", thousands(kv.LiveHits), "次", valueStyle},
	}
	if kv.Saved > 0 {
		rows = append(rows, statsSystemRow{"保存快照", thousands(kv.Saved), "次", dimStyle})
	}
	// 放弃项只在真的发生过时占行：为 0 时不必提醒「什么都没发生」。
	if kv.SkipShort > 0 {
		rows = append(rows, statsSystemRow{"前缀过短", thousands(kv.SkipShort), "次", warnStyle})
	}
	if kv.SkipOversize > 0 {
		rows = append(rows, statsSystemRow{"超预算", thousands(kv.SkipOversize), "次", warnStyle})
	}
	if kv.Skipped() > 0 {
		rows = append(rows, statsSystemRow{"未命中", thousands(kv.Skipped()), "次", dimStyle})
	}
	if kv.Evicted > 0 {
		rows = append(rows, statsSystemRow{"被淘汰", thousands(kv.Evicted), "份", dimStyle})
	}
	return rows
}

// statsKVLine 单行版 KV 状态（「调用用量」面板高度不足时用）：一份、体积、恢复次数。
func statsKVLine(s Snapshot) string {
	if !s.HasKV {
		return "未启用跨调用缓存"
	}
	kv := s.KV
	text := fmt.Sprintf("%d 份 %.0fMiB · 恢复 %s 次 · 现场 %s 次",
		kv.Entries, kv.ResidentMB, thousands(kv.Restored), thousands(kv.LiveHits))
	if kv.SkipShort+kv.SkipOversize > 0 {
		text += fmt.Sprintf(" · 放弃 %s 次", thousands(kv.SkipShort+kv.SkipOversize))
	}
	return text
}

// compactSpeed 速度的窄栏写法：千位以上折算为 k，避免长数字挤掉标签。
func compactSpeed(v float64) string {
	switch {
	case v >= 1000:
		return fmt.Sprintf("%.1fk", v/1000)
	default:
		return fmt.Sprintf("%.1f", v)
	}
}

// compactTokens token 数的窄栏写法：千 / 百万折算，保留一位小数。
func compactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

// statsSystemBody 「系统参数」面板内容：只放进程健康度，模型用量交给
// 相邻的「调用用量」面板；构建版本作为本次构建的标识放在最下方。
func statsSystemBody(w int, s Snapshot) []string {
	out := statsRowsBody(w, statsProcessRows(s), 12)
	out = append(out, "", statsBuildLine(s))
	return out
}

// statsUsageBody 「调用用量」面板内容：token 用量之后接一段引擎 KV 前缀缓存状态。
//
// h 为该面板可用行数（0 表示不限）：放不下时优先保 token 用量，KV 段整段让位，
// 而不是只露出半截标题。未启用跨调用缓存时整段不出现。
func statsUsageBody(w int, s Snapshot, h int) []string {
	stats := s.Stats
	out := statsRowsBody(w, statsUsageRows(stats), 12)
	if stats.UnmeteredCalls > 0 {
		out = append(out, "", "  "+dimStyle.Render(fmt.Sprintf(
			"未报用量 %s 次：模型未返回 token 用量，不计入 token / 速度 / 命中率",
			thousands(stats.UnmeteredCalls))))
	}
	if !s.HasKV {
		return out
	}
	rows := statsKVRows(s)
	need := len(out) + 2 + len(rows)
	if h > 0 && need > h {
		// 高度不够就只留一行摘要，标题与数值都还在。
		if len(out)+2 <= h {
			out = append(out, "", "  "+dimStyle.Render("KV "+statsKVLine(s)))
		}
		return out
	}
	out = append(out, "", "  "+dimStyle.Render("KV 快照"))
	return append(out, statsRowsBody(w, rows, 8)...)
}

// statsSpeedBody 速度与命中率面板内容（推理实况右栏使用紧凑渲染，
// 完整宽面板在帮助或独立布局中也可复用）。
func statsSpeedBody(w int, stats ModelCallStats) []string {
	return statsRowsBody(w, statsSpeedRows(stats), 12)
}

// personaAgentKeys 两个人格的引擎标识：月华 / 琉璃。
var personaAgentKeys = []string{"lunar", "crystal"}

// isPersonaAgent 判断标识是否属于人格本体（不含子智能体）。
func isPersonaAgent(agent string) bool {
	for _, key := range personaAgentKeys {
		if agent == key {
			return true
		}
	}
	return false
}

// personaUsage 两个人格的实测用量合计；没有分项数据时 ok=false。
func personaUsage(stats ModelCallStats) (AgentUsage, bool) {
	var sum AgentUsage
	for _, key := range personaAgentKeys {
		usage, ok := stats.AgentUsage[key]
		if !ok {
			continue
		}
		sum.Calls += usage.Calls
		sum.PromptTokens += usage.PromptTokens
		sum.CachedPromptTokens += usage.CachedPromptTokens
	}
	return sum, sum.PromptTokens > 0
}

// agentUsageRow 按智能体拆分的表格行。
type agentUsageRow struct {
	Agent string
	Usage AgentUsage
}

// agentUsageSorted 只保留有实测输入的智能体，按输入 token 降序（同量按标识升序）。
func agentUsageSorted(stats ModelCallStats) []agentUsageRow {
	rows := make([]agentUsageRow, 0, len(stats.AgentUsage))
	for agent, usage := range stats.AgentUsage {
		if usage.PromptTokens <= 0 {
			continue
		}
		rows = append(rows, agentUsageRow{Agent: agent, Usage: usage})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Usage.PromptTokens != rows[j].Usage.PromptTokens {
			return rows[i].Usage.PromptTokens > rows[j].Usage.PromptTokens
		}
		return rows[i].Agent < rows[j].Agent
	})
	return rows
}

// statsAgentSummary 一行讲清「人格自己多少、全体多少、被谁稀释」。
func statsAgentSummary(stats ModelCallStats, rows []agentUsageRow) string {
	parts := make([]string, 0, 3)
	if persona, ok := personaUsage(stats); ok {
		parts = append(parts, fmt.Sprintf("人格合计 %.1f%%", persona.CacheHitRate()*100))
	}
	if stats.PromptTokens > 0 {
		parts = append(parts, fmt.Sprintf("全体 %.1f%%", stats.CacheHitRate()*100))
	}
	var top *agentUsageRow
	for i := range rows {
		if isPersonaAgent(rows[i].Agent) {
			continue
		}
		// 按「实际解码 token」挑稀释者：输入再大，只要命中就基本不拖慢预填充。
		if top == nil || rows[i].Usage.DecodedTokens() > top.Usage.DecodedTokens() {
			top = &rows[i]
		}
	}
	if top != nil && stats.PromptTokens > 0 {
		share := float64(top.Usage.PromptTokens) * 100 / float64(stats.PromptTokens)
		parts = append(parts, fmt.Sprintf(
			"最大稀释 %s 占输入 %.1f%% / 命中 %.1f%%",
			top.Agent, share, top.Usage.CacheHitRate()*100))
	}
	return strings.Join(parts, " · ")
}

// statsAgentBody 「智能体命中」面板：每个智能体的调用 / 输入 / 命中与输入占比。
//
// 人格行直接回答「人格自己那一跳是多少」；按输入 token 降序排列，
// 排在前面的非人格智能体就是稀释全体命中率的主要来源。
func statsAgentBody(w int, stats ModelCallStats) []string {
	rows := agentUsageSorted(stats)
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, 0, len(rows)+2)
	for _, line := range wrapPlain(statsAgentSummary(stats, rows), maxInt(10, w-2)) {
		out = append(out, "  "+dimStyle.Render(line))
	}

	const callsW, promptW, decodedW, hitW, shareW = 6, 8, 8, 7, 7
	agentW := w - 2 - (callsW + promptW + decodedW + hitW + shareW + 5)
	if agentW < 12 {
		// 窄屏退化为一人一行，避免把智能体标识截断成无法辨认的前缀。
		for _, row := range rows {
			text := fmt.Sprintf("%s %.1f%% · %s次 · 输入 %s / 解码 %s",
				row.Agent, row.Usage.CacheHitRate()*100,
				thousands(row.Usage.Calls),
				compactTokens(row.Usage.PromptTokens), compactTokens(row.Usage.DecodedTokens()))
			for _, line := range wrapPlain(text, maxInt(10, w-2)) {
				out = append(out, "  "+line)
			}
		}
		return out
	}

	out = append(out, "",
		"  "+dimStyle.Render(fitWidth("智能体", agentW))+
			" "+rightAlign("调用", dimStyle, callsW)+
			" "+rightAlign("输入", dimStyle, promptW)+
			" "+rightAlign("解码", dimStyle, decodedW)+
			" "+rightAlign("命中率", dimStyle, hitW)+
			" "+rightAlign("占比", dimStyle, shareW))
	for _, row := range rows {
		hit := row.Usage.CacheHitRate()
		hitStyle := okStyle
		if hit < 0.5 {
			hitStyle = warnStyle
		}
		share := 0.0
		if stats.PromptTokens > 0 {
			share = float64(row.Usage.PromptTokens) * 100 / float64(stats.PromptTokens)
		}
		out = append(out, "  "+
			labelStyle.Render(fitWidth(row.Agent, agentW))+
			" "+rightAlign(thousands(row.Usage.Calls), dimStyle, callsW)+
			" "+rightAlign(compactTokens(row.Usage.PromptTokens), valueStyle, promptW)+
			" "+rightAlign(compactTokens(row.Usage.DecodedTokens()), valueStyle, decodedW)+
			" "+rightAlign(fmt.Sprintf("%.1f%%", hit*100), hitStyle, hitW)+
			" "+rightAlign(fmt.Sprintf("%.1f%%", share), dimStyle, shareW))
	}
	return out
}

// statsRowsBody 统一的数值网格：标签定宽、数值右对齐、单位独立成列。
func statsRowsBody(w int, rows []statsSystemRow, labelW int) []string {
	numW, unitW := 3, 0
	for _, r := range rows {
		numW = maxInt(numW, dispWidth(r.value))
		unitW = maxInt(unitW, dispWidth(r.unit))
	}
	numW = minInt(numW, maxInt(4, w-2-labelW-2-unitW))
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, "  "+
			dimStyle.Render(fitWidth(r.label, labelW))+"  "+
			rightAlign(r.value, r.style, numW)+"  "+
			dimStyle.Render(fitWidth(r.unit, unitW)))
	}
	return out
}

// statsRailRows 推理实况右栏的紧凑数值行：标签列更窄，单位单独一列。
func statsRailRows(w int, rows []statsSystemRow, labelW int) []string {
	unitW := 0
	numW := 4
	for _, r := range rows {
		numW = maxInt(numW, dispWidth(r.value))
		unitW = maxInt(unitW, dispWidth(r.unit))
	}
	numW = minInt(numW, maxInt(3, w-labelW-2-unitW))
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		line := dimStyle.Render(fitWidth(r.label, labelW)) +
			" " + rightAlign(r.value, r.style, numW)
		if r.unit != "" {
			line += " " + dimStyle.Render(fitWidth(r.unit, unitW))
		}
		out = append(out, fitWidth(line, w))
	}
	return out
}

// statsBuildLine 构建版本行：整行排版而不进数值网格，避免版本号被数值列宽截断。
func statsBuildLine(s Snapshot) string {
	if v := s.BuildVersion; v != "" {
		return "  " + dimStyle.Render("构建 "+v)
	}
	return "  " + dimStyle.Render("构建版本未知")
}

// statusLabelValue 定宽标签 + 按状态着色的数值（绿=正常 / 黄=注意 / 红=异常）。
func statusLabelValue(label, value string, style lipgloss.Style, labelW int) string {
	return dimStyle.Render(fitWidth(label, labelW)) + style.Render(value)
}

// highBadStyle 越高越差：≥ errAt 红，≥ warnAt 黄，其余绿。
func highBadStyle(value, warnAt, errAt float64) lipgloss.Style {
	switch {
	case value >= errAt:
		return errStyle
	case value >= warnAt:
		return warnStyle
	default:
		return okStyle
	}
}

// lowBadStyle 越低越差：≤ errBelow 红，≤ warnBelow 黄，其余绿。
func lowBadStyle(value, warnBelow, errBelow float64) lipgloss.Style {
	switch {
	case value <= errBelow:
		return errStyle
	case value <= warnBelow:
		return warnStyle
	default:
		return okStyle
	}
}
