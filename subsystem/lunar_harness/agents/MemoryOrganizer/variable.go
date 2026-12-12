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

	// batchToolName 批量标准化结果的提交工具
	batchToolName = "submit_memory_batch"
	// fitToolName 超长正文处理结果的提交工具
	fitToolName = "submit_memory_fit"
	// summaryToolName 轮转摘要的提交工具
	summaryToolName = "submit_memory_summary"

	// modelTimeout 单次调用超时
	modelTimeout = 3 * time.Minute
	// attempts 总尝试次数（含首次）
	attempts = 3

	// SummaryMinRunes 摘要的建议下限：太短说明连主干都没留下。
	SummaryMinRunes = 40
	// SummaryMaxRunes 摘要的硬上限：只作上下文压缩参考，不能反过来占满窗口。
	SummaryMaxRunes = 400
	// RetainPerBatchMax 一批记忆最终保留的条数上限。
	// 记忆允许模糊：宁可少记几条主干，也不把整批流水账都写进库。
	RetainPerBatchMax = 12
)
