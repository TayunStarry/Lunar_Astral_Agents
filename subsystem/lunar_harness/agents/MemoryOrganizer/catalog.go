package MemoryOrganizer

// catalog.go 控制台「工具列表」屏的目录条目。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ToolCatalog 返回记忆整理智能体的工具清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:   AgentID,
		Name: RoleName,
		Note: "记忆整理：相似条目归类与超长正文处理（精简或拆分）。",
		Tools: []agentinfo.Tool{
			{Name: mergeToolName, Description: "提交一组相似记忆整理后的条目，或显式舍弃整组"},
			{Name: fitToolName, Description: "提交超长记忆处理结果：精简成一条或拆成多条"},
		},
	}}
}
