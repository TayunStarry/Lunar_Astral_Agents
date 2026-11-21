package config

import (
	"fmt"
	"strings"
)

func FormatToolsForPrompt(tools []ToolDefData) string {
	if len(tools) == 0 {
		return ""
	}

	var builder strings.Builder
	builder.WriteString("## 可用工具\n\n")
	builder.WriteString("调用方式：直接发起原生工具调用（tool_calls），参数按下面的定义填。\n")
	builder.WriteString("工具返回结果会追加到对话中供你参考。\n\n")

	hasDeferredHint := false
	for i, tool := range tools {
		v := tool.Visibility
		if v == "" {
			v = "visible"
		}
		toolType := tool.ToolType
		if toolType == "" {
			toolType = "action"
		}

		builder.WriteString(fmt.Sprintf("%d. **%s**", i+1, tool.Name))
		if v == "deferred" {
			builder.WriteString(" [需通过 tool_search 搜索发现]")
			hasDeferredHint = true
		}
		if toolType == "long_running" {
			builder.WriteString(fmt.Sprintf(" [长时任务, 预计%d秒]", tool.TimeoutSec))
		}
		builder.WriteString("\n")

		if tool.Description != "" {
			builder.WriteString(fmt.Sprintf("   %s\n", tool.Description))
		}

		if len(tool.Parameters) > 0 {
			builder.WriteString("   参数：\n")
			for _, param := range tool.Parameters {
				required := ""
				if param.Required {
					required = "，必填"
				}
				desc := ""
				if param.Description != "" {
					desc = fmt.Sprintf(" — %s", param.Description)
				}
				builder.WriteString(fmt.Sprintf("   · %s (%s%s)%s\n",
					param.Name, param.Type, required, desc))
			}
		}
		builder.WriteString("\n")
	}

	if hasDeferredHint {
		builder.WriteString("\n---\n<system-reminder>\n")
		builder.WriteString("标记 [需通过 tool_search 搜索发现] 的工具属于隐藏工具，")
		builder.WriteString("不直接可见。如需使用，请先调用 **tool_search** 搜索该工具，")
		builder.WriteString("搜索结果会返回工具的完整定义和参数说明。")
		builder.WriteString("\n</system-reminder>\n\n")
	}

	return builder.String()
}
