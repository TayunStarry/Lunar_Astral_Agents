package LifePlanner

// catalog.go 工具目录条目（生活规划只做结构化设计，不对外暴露工具）。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ToolCatalog 返回生活规划智能体的工具清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:    AgentID,
		Name:  RoleName,
		Note:  "生活规划：按随机生活主题深度设计完整生活事件（4-16 步），写清每一步的地点、行为、剧情、插曲与心情变化。",
		Tools: []agentinfo.Tool{},
	}}
}
