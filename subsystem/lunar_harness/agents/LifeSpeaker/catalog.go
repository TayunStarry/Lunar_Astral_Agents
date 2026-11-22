package LifeSpeaker

// catalog.go 生活发言智能体的能力目录（供控制台「工具列表」屏展示）。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

func init() {
	toolreg.Register(AgentID, toolreg.Schema{
		Name:        submitToolName,
		Description: "提交月华要说的这一句话与投递方式。",
	})
}

// ToolCatalog 返回生活发言的能力。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:    AgentID,
		Name:  RoleName,
		Note:  "生活发言：载入月华人设与刚刚做过的事，构造一句感想、关切或时间提醒。",
		Tools: agentinfo.ToolsFromRegistry(AgentID),
	}}
}
