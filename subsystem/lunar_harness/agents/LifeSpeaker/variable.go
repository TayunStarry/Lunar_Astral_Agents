package LifeSpeaker

// variable.go 生活发言智能体的标识、提示词与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识。
	AgentID = "life_speaker"
	// RoleName 实况角色标签。
	RoleName = agentinfo.NameLifeSpeaker
	// promptFile 生活发言提示词。
	promptFile = "lifeSpeakerRole.md"
	// submitToolName 提交发言的工具名。
	submitToolName = "submit_utterance"
	// modelTimeout 单次发言调用超时。
	modelTimeout = 60 * time.Second
	// attempts 发言总尝试次数（含首次）。
	attempts = 2
)
