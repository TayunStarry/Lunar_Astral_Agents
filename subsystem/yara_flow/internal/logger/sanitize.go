package logger

import "unicode/utf8"

// TruncateContent 截断长文本内容，超过 maxLen 字符时截断并添加省略标记
// 用于日志中记录用户消息/回复内容时避免完整记录
func TruncateContent(content string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 50
	}
	n := utf8.RuneCountInString(content)
	if n <= maxLen {
		return content
	}
	runes := []rune(content)
	return string(runes[:maxLen]) + "...(truncated)"
}
