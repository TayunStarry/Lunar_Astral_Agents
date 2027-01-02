package LifePlanner

// catalog.go 工具目录条目（生活规划只做结构化事件模板设计，不对外暴露工具）。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ToolCatalog 返回生活规划智能体的工具清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:    AgentID,
		Name:  RoleName,
		Note:  "生活规划：按随机生活主题设计带分支的情境事件模板（情境节点、可选行动、行动后果与数值效果，不写台词、不固定演出顺序）。",
		Tools: []agentinfo.Tool{},
	}}
}
