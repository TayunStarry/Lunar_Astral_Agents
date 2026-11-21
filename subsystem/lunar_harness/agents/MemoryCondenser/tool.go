package MemoryCondenser

// tool.go 记忆精简智能体的函数调用声明：提交精简后的正文。

import "LunarSubsystem/LunarHarness/protocol/agentbase"

// toolDefinitions 返回精简智能体可用的全部工具。
func toolDefinitions() []agentbase.ToolDefinition {
	return []agentbase.ToolDefinition{condenseTool()}
}

// condenseTool 提交精简后的单条记忆正文。
func condenseTool() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        toolName,
			Description: "提交精简后的单条记忆正文。优先调用本工具；正文尽量控制在字符上限以内，实在压不下去也要提交完整结果，不要省略事实。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"content": map[string]any{
						"type":        "string",
						"description": "精简后的记忆正文：保留全部独立事实，去掉重复表述与冗余修饰，不添加原文没有的信息",
					},
				},
				"required":             []string{"content"},
				"additionalProperties": false,
			},
		},
	}
}
