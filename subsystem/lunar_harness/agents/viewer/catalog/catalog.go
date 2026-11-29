// Package catalog 观影族的工具目录汇总入口。
//
// 观影自动体系拆除后，族内只保留「观影阅片」一个成员：它负责读取视频材料并写观感，
// 播放 / 评论 / 发动态由观影工具（`agents/Watch`）直接完成。
package catalog

import (
	"LunarSubsystem/LunarHarness/agents/viewer/ViewerScreening"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// AgentIDs 返回在 protocol/toolreg 登记过阶段能力的成员 ID。
func AgentIDs() []string {
	return []string{ViewerScreening.AgentID}
}

// ToolCatalogs 返回族内各成员的工具目录。
func ToolCatalogs() []agentinfo.Agent {
	return ViewerScreening.ToolCatalog()
}
