package LifeChooser

// variable.go 生活选择智能体的标识、提示词与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识。
	AgentID = "life_chooser"
	// RoleName 实况角色标签。
	RoleName = agentinfo.NameLifeChooser
	// promptFile 生活选择提示词。
	promptFile = "lifeChooserRole.md"
	// chooseToolName 提交选择结果的工具名。
	chooseToolName = "choose_life_event"
	// modelTimeout 单次选择调用超时。
	modelTimeout = 60 * time.Second
	// attempts 选择总尝试次数（含首次）。
	attempts = 2
)
