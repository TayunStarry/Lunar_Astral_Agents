package MemoryConsolidator

// tool.go 记忆整合智能体的函数调用声明：提交合并结果或舍弃整组。

import "LunarSubsystem/LunarHarness/protocol/agentbase"

// toolDefinitions 返回整合智能体可用的全部工具。
func toolDefinitions() []agentbase.ToolDefinition {
	return []agentbase.ToolDefinition{mergeTool(), discardTool()}
}

// mergeTool 提交整合后的单条正文。
func mergeTool() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        mergeToolName,
			Description: "提交这组相似记录整合后的单条聊天记录正文。必须调用本工具，禁止把结果写在正文里。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"content": map[string]any{
						"type":        "string",
						"description": "整合后的单条聊天记录正文：保留全部独立事实，去掉重复表述，不添加原文没有的信息",
					},
				},
				"required":             []string{"content"},
				"additionalProperties": false,
			},
		},
	}
}

// discardTool 提交舍弃决定：整组记录没有可整理的明确正文。
func discardTool() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        discardToolName,
			Description: "这组记录没有可整理的明确正文时调用：例如纯表情、纯符号、纯噪声碎片。调用后整组记录会被舍弃。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"reason": map[string]any{
						"type":        "string",
						"description": "舍弃理由（简短说明为什么没有可整理的明确正文）",
					},
				},
				"additionalProperties": false,
			},
		},
	}
}
