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
		Note: "记忆整理：批量去重合并、拆分超长条目、丢弃无价值内容，并生成轮转摘要。",
		Tools: []agentinfo.Tool{
			{Name: batchToolName, Description: "提交一批记忆标准化后的最终条目"},
			{Name: fitToolName, Description: "提交超长记忆处理结果：精简成一条或拆成多条"},
			{Name: summaryToolName, Description: "提交一段无用户标识的上下文压缩摘要"},
		},
	}}
}
