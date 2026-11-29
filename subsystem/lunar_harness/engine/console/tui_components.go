package console

// ui_components.go 全屏共享的渲染小部件（表单行、表单框、二维码、居中）。

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/skip2/go-qrcode"
)

// ==== 共享渲染组件 ====

// fieldRow 表单行：标签定宽 + 输入框（聚焦时高亮并加 ▸ 标记）
func fieldRow(label string, input textinput.Model, focused bool, labelW int) string {
	mark := "  "
	name := dimStyle.Render(fitWidth(label, labelW))
	if focused {
		mark = cursorStyle.Render("▸ ")
		name = selectStyle.Render(fitWidth(label, labelW))
	}
	return mark + name + input.View()
}

// formBox 表单框：给输入区加一层圆角描边，聚焦范围更明确
func formBox(lines []string, width int) []string {
	if width < 12 {
		return lines
	}
	inner := width - 4
	out := make([]string, 0, len(lines)+2)
	out = append(out, composeRule("╭", "╮", "", "", "─", width))
	for _, l := range lines {
		out = append(out, ruleStyle.Render("│ ")+fitWidth(l, inner)+ruleStyle.Render(" │"))
	}
	out = append(out, composeRule("╰", "╯", "", "", "─", width))
	return out
}

// panel 带标题的圆角面板：标题嵌在左上边框，内容严格铺满 w 列 × h 行。
//
// 与 sectionRule 的区别是「有边界」：多个面板并排时，等宽面板的边框天然对齐，
// 某一侧内容较少时，空白被收在框内而不是在屏幕底部摊成一片（用户实测反馈）。
// h 含上下边框；内容不足则补空行，超出则裁剪。
func panel(title string, body []string, w, h int) []string {
	return titledPanel(title, "", body, w, h)
}

// titledPanel 标题面板的变体：右段额外承载一条说明（如构建版本），
// 与标题共享同一条上边框，不再单独占一行内容高度。
func titledPanel(title, note string, body []string, w, h int) []string {
	if w < 12 || h < 3 {
		return nil
	}
	innerW, innerH := w-4, h-2
	right := ""
	if note != "" {
		right = dimStyle.Render(note)
	}
	out := make([]string, 0, h)
	out = append(out, composeRule("╭", "╮", sectionStyle.Render(title), right, "─", w))
	for _, l := range fitLines(body, innerH) {
		out = append(out, ruleStyle.Render("│ ")+fitWidth(l, innerW)+ruleStyle.Render(" │"))
	}
	out = append(out, composeRule("╰", "╯", "", "", "─", w))
	return out
}

// generateQRText 生成终端半块字符二维码
func generateQRText(url string) string {
	qr, err := qrcode.New(url, qrcode.Low)
	if err != nil {
		return ""
	}
	qr.DisableBorder = true
	return qr.ToSmallString(false)
}

// qrLines 把半块字符二维码拆成文本行（一个字符宽 = 1 模块，一行文本 = 2 模块高）。
//
// 宽度超出面板可用列时返回 nil：横向裁切会让二维码彻底失效，宁可降级为文字地址。
func qrLines(qrText string, w int) []string {
	qrText = strings.TrimRight(qrText, "\n")
	if qrText == "" {
		return nil
	}
	lines := strings.Split(qrText, "\n")
	if w > 0 && dispWidth(lines[0]) > w {
		return nil
	}
	return lines
}

// centerBlock 整块内容按宽度居中（按显示宽度补足左侧空格）
func centerBlock(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		d := dispWidth(l)
		if d >= width {
			out = append(out, truncTo(l, width))
			continue
		}
		pad := (width - d) / 2
		out = append(out, strings.Repeat(" ", pad)+l)
	}
	return out
}

// centerBlockV 同时按宽度与高度居中：先横向居中，再在顶部补空行。
// 内容高于区域时不裁切，顶部对齐交由外层 fitLines 处理（二维码必须完整）。
func centerBlockV(lines []string, width, height int) []string {
	out := centerBlock(lines, width)
	if height <= len(out) {
		return out
	}
	top := (height - len(out)) / 2
	blank := strings.Repeat(" ", maxInt(0, width))
	pad := make([]string, top)
	for i := range pad {
		pad[i] = blank
	}
	return append(pad, out...)
}
