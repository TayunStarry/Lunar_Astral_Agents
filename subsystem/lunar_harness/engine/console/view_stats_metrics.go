package console

// view_stats_metrics.go 「运行状态」屏的概览与模型计量内容（纯渲染，无状态）。
//
// 排版约定（按实测反馈重排）：
//   - 概览是固定列网格：标签列定宽、数值列右对齐，行与行之间留出空行；
//   - 模型计量把数值列与单位列分开，数值右对齐，上下行的位数与单位天然成列；
//   - 颜色只保留语义三色（绿=正常 / 黄=注意 / 红=异常），其余数值统一中性色。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// statsOverviewBody 概览面板内容：3 列网格（窄屏 2 列），标签与数值各自对齐。
//
// 构建版本不在这里：它是本次构建的标识，放进数值网格会被单元格宽度截断，
// 统一由「概览」标题右段承载（见 viewStats）。前端群聊的在线状态只保留
// 「前端窗口」面板一处，避免同一状态在两块面板里重复。
func (m appModel) statsOverviewBody(w int, s Snapshot) []string {
	cells := []struct {
		label string
		value string
		style lipgloss.Style
	}{
		{"运行", formatDuration(s.Uptime), valueStyle},
		{"CPU", fmt.Sprintf("%.1f%%", s.CPUPercent), highBadStyle(s.CPUPercent, 50, 80)},
		{"内存", fmt.Sprintf("%.0f MB", s.WorkingSetMB), valueStyle},
		{"可用", fmt.Sprintf("%.0f MB", s.SysAvailMB), lowBadStyle(s.SysAvailMB, 2048, 512)},
		{"Go 堆", fmt.Sprintf("%.1f MB", s.HeapMB), valueStyle},
		{"协程", strconv.Itoa(s.Goroutines), valueStyle},
	}

	cols := 2
	if w >= 60 {
		cols = 3
	}
	const gap, labelW = 3, 8
	cellW := maxInt(labelW+6, (w-2-(cols-1)*gap)/cols)
	valueW := cellW - labelW - 1

	out := make([]string, 0, (len(cells)+cols-1)/cols)
	for i := 0; i < len(cells); i += cols {
		var b strings.Builder
		b.WriteString("  ")
		for j := 0; j < cols && i+j < len(cells); j++ {
			if j > 0 {
				b.WriteString(strings.Repeat(" ", gap))
			}
			c := cells[i+j]
			b.WriteString(dimStyle.Render(fitWidth(c.label, labelW)))
			b.WriteString(" ")
			b.WriteString(rightAlign(c.value, c.style, valueW))
		}
		out = append(out, b.String())
	}
	return out
}

// statsModelBody 模型计量面板内容：标签 / 数值 / 单位三列，数值右对齐。
//
// 输入与输出拆成独立行（原先挤在「总上下文」一行里，长短不一的数字互相推挤），
// 也不再给输入/输出分别上蓝、粉两色——同一张表里只有一种数值色更易扫读。
func statsModelBody(w int, stats ModelCallStats) []string {
	const labelW = 8
	rows := []struct {
		label string
		value string
		unit  string
	}{
		{"调用次数", thousands(stats.Calls), "次"},
		{"总上下文", thousands(stats.Total()), "token"},
		{"输入", thousands(stats.PromptTokens), "token"},
		{"输出", thousands(stats.CompletionTokens), "token"},
		{"平均速度", fmt.Sprintf("%.1f", stats.SpeedTokensPerSec()), "token/s"},
		{"缓存命中", fmt.Sprintf("%.1f", stats.CacheHitRate()*100), "%"},
		{"峰值输入", thousands(stats.MaxPromptTokens), "token"},
		{"平均输入", fmt.Sprintf("%.0f", stats.AvgContext()), "token"},
		{"峰值输出", thousands(stats.MaxCompletionTokens), "token"},
		{"平均输出", fmt.Sprintf("%.0f", stats.AvgCompletionPerCall()), "token"},
	}

	numW, unitW := 3, 0
	for _, r := range rows {
		numW = maxInt(numW, dispWidth(r.value))
		unitW = maxInt(unitW, dispWidth(r.unit))
	}
	numW = minInt(numW, maxInt(4, w-2-labelW-2-unitW))

	out := make([]string, 0, len(rows)+3)
	for _, r := range rows {
		out = append(out, "  "+
			dimStyle.Render(fitWidth(r.label, labelW))+"  "+
			rightAlign(r.value, valueStyle, numW)+"  "+
			dimStyle.Render(fitWidth(r.unit, unitW)))
	}
	if stats.EstimatedCalls > 0 {
		out = append(out, "", "  "+dimStyle.Render(fmt.Sprintf("其中 %d 次调用为估算值", stats.EstimatedCalls)))
	}
	return out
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
