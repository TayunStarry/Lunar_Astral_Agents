package console

// view_stats_metrics.go 「运行状态」屏「系统参数」面板的内容（纯渲染，无状态）。
//
// 排版约定（按实测反馈重排）：
//   - 标签列定宽、数值列右对齐、单位独立成列，上下行的位数与单位天然成列；
//   - 同一列内按重要性自上而下：进程健康度 → 调用规模 → 输入 / 输出明细 → 构建版本，
//     分组之间留一空行，既不另起通栏，也不让同类数值分散在两条横栏里；
//   - 颜色只保留语义三色（绿=正常 / 黄=注意 / 红=异常），其余数值统一中性色。

import (
	"fmt"
	"strconv"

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

// statsModelRows 模型调用明细：先看调用规模（次数 / 总量 / 平均消耗），
// 再分别看输入与输出的总量、速度、峰值与均值。
//
// 输入与输出速度都以 token/s 计，但输入速度只算实际解码的预填充 token。
// 缓存命中率只保留在计量数据里（输入速度要用），不再上屏：这个口径下数值长期偏低，
// 摆在界面上只会让人误读成引擎没在复用上下文。
func statsModelRows(stats ModelCallStats) []statsSystemRow {
	return []statsSystemRow{
		{"调用次数", thousands(stats.Calls), "次", valueStyle},
		{"调用总量", thousands(stats.Total()), "token", valueStyle},
		{"平均消耗", fmt.Sprintf("%.0f", stats.AvgPerCall()), "token", valueStyle},
		{"总输入量", thousands(stats.PromptTokens), "token", valueStyle},
		{"输入速度", fmt.Sprintf("%.1f", stats.InputSpeedTokensPerSec()), "token/s", valueStyle},
		{"峰值输入", thousands(stats.MaxPromptTokens), "token", valueStyle},
		{"平均输入", fmt.Sprintf("%.0f", stats.AvgContext()), "token", valueStyle},
		{"总输出量", thousands(stats.CompletionTokens), "token", valueStyle},
		{"输出速度", fmt.Sprintf("%.1f", stats.SpeedTokensPerSec()), "token/s", valueStyle},
		{"峰值输出", thousands(stats.MaxCompletionTokens), "token", valueStyle},
		{"平均输出", fmt.Sprintf("%.0f", stats.AvgCompletionPerCall()), "token", valueStyle},
	}
}

// statsSystemBody 「系统参数」面板内容：进程健康度与模型计量共用一套列宽，
// 分组之间空一行；构建版本作为本次构建的标识放在最下方（重要性最低）。
func statsSystemBody(w int, s Snapshot) []string {
	const labelW = 8
	groups := [][]statsSystemRow{statsProcessRows(s), statsModelRows(s.Stats)}

	rows := 0
	numW, unitW := 3, 0
	for _, g := range groups {
		rows += len(g)
		for _, r := range g {
			numW = maxInt(numW, dispWidth(r.value))
			unitW = maxInt(unitW, dispWidth(r.unit))
		}
	}
	numW = minInt(numW, maxInt(4, w-2-labelW-2-unitW))

	out := make([]string, 0, rows+len(groups)+3)
	for gi, g := range groups {
		if gi > 0 {
			out = append(out, "")
		}
		for _, r := range g {
			out = append(out, "  "+
				dimStyle.Render(fitWidth(r.label, labelW))+"  "+
				rightAlign(r.value, r.style, numW)+"  "+
				dimStyle.Render(fitWidth(r.unit, unitW)))
		}
	}
	if s.Stats.EstimatedCalls > 0 {
		out = append(out, "  "+dimStyle.Render(fmt.Sprintf("其中 %d 次调用为估算值", s.Stats.EstimatedCalls)))
	}
	out = append(out, "", statsBuildLine(s))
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
