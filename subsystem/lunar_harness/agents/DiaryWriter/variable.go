package DiaryWriter

// variable.go 日记书写智能体的标识、提示词与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识。
	AgentID = "diary_writer"
	// Role 实况角色标签。
	Role = agentinfo.NameDiaryWriter
	// promptFile 日记任务提示词（内含 {base-persona} 基础人设占位符）。
	promptFile = "diaryWrite.md"

	// modelTimeout 单篇日记的模型调用超时。
	modelTimeout = 3 * time.Minute
	// attempts 总尝试次数（含首次）。
	attempts = 3
)
