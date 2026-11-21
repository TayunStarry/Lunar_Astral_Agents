package agentcore

import "strings"

// ToolOutcome 是一次工具执行的结果：成功与否 + 给模型看的最终文本。
// 三个入口以前各自拼字符串，现在统一用它表达，再交给 FormatToolOutcomes。
type ToolOutcome struct {
	OK      bool
	Content string
}

// FormatToolOutcomes 是工具结果进入上下文的唯一格式化实现。
// 成功结果原样保留；失败结果统一加 "失败: " 前缀；全部为空时给一句可读兜底。
func FormatToolOutcomes(outcomes []ToolOutcome) string {
	parts := make([]string, 0, len(outcomes))
	for _, o := range outcomes {
		if o.OK {
			if strings.TrimSpace(o.Content) != "" {
				parts = append(parts, o.Content)
			}
			continue
		}
		parts = append(parts, "失败: "+strings.TrimSpace(o.Content))
	}
	if len(parts) == 0 {
		return "工具执行完成，无返回结果"
	}
	return strings.Join(parts, "\n")
}
