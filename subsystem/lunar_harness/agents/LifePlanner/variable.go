package LifePlanner

// variable.go 生活规划智能体的标识、提示词与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识
	AgentID = "life_planner"
	// RoleName 实况角色标签
	RoleName = agentinfo.NameLifePlanner
	// promptFile 生活规划提示词
	promptFile = "lifePlannerRole.md"
	// submitToolName 提交规划结果的工具名
	submitToolName = "submit_life_plan"
	// modelTimeout 单次规划调用超时
	modelTimeout = 60 * time.Second
	// attempts 规划总尝试次数（含首次）
	attempts = 2
)
