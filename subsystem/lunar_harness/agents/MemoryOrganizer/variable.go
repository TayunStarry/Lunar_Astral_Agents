package MemoryOrganizer

// variable.go 记忆整理智能体的标识、提示词与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识
	AgentID = "memory_organizer"
	// RoleName 实况角色标签（沿用用户点名的固定名）
	RoleName = agentinfo.NameMemoryOrganizer
	// promptFile 记忆整理提示词
	promptFile = "memoryOrganizerRole.md"
	// mergeToolName 相似组整理结果的提交工具
	mergeToolName = "submit_memory_entries"
	// fitToolName 超长正文处理结果的提交工具
	fitToolName = "submit_memory_fit"
	// modelTimeout 单次调用超时
	modelTimeout = 3 * time.Minute
	// attempts 总尝试次数（含首次）
	attempts = 3
)
