package LifeChooser

// catalog.go 生活选择智能体的能力目录（供控制台「工具列表」屏展示）。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

func init() {
	toolreg.Register(AgentID, toolreg.Schema{
		Name:        chooseToolName,
		Description: "从当前仍有额度的事件类型里选择一个作为本轮要做的事。",
	})
}

// ToolCatalog 返回生活选择的能力。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:    AgentID,
		Name:  RoleName,
		Note:  "生活链事件选择：基于心情与当前时间，在仍有额度的事件类型里挑一个。",
		Tools: agentinfo.ToolsFromRegistry(AgentID),
	}}
}
