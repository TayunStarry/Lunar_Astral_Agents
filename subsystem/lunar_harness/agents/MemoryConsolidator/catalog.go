package MemoryConsolidator

// catalog.go 记忆整合的能力目录（供控制台「工具列表」屏展示）。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

func init() {
	toolreg.Register(AgentID,
		toolreg.Schema{
			Name:        mergeToolName,
			Description: "通过 function calling 提交整合后的单条聊天记录正文。",
		},
		toolreg.Schema{
			Name:        discardToolName,
			Description: "整组记录没有可整理的明确正文时提交舍弃决定，由生活链删除该组记录。",
		},
	)
}

// ToolCatalog 返回记忆整合的能力。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:    AgentID,
		Name:  modelRole,
		Note:  "生活链记忆整理：把一组高度相似的聊天记录整合成一条；没有明确正文时舍弃整组。",
		Tools: agentinfo.ToolsFromRegistry(AgentID),
	}}
}
