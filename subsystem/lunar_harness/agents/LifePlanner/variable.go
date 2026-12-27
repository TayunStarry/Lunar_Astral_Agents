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
	// Module 日志模块名
	Module = agentinfo.NameLifePlanner
	// promptFile 生活规划提示词
	promptFile = "lifePlanner.md"
	// submitToolName 生活事件设计结果的提交工具
	submitToolName = "submit_life_event"

	// modelTimeout 单次设计调用超时
	modelTimeout = 3 * time.Minute
	// attempts 总尝试次数（含首次）
	attempts = 3

	// MinSteps 一个完整生活事件至少需要触发的轮数
	MinSteps = 4
	// MaxSteps 一个完整生活事件最多触发的轮数
	MaxSteps = 16

	// MinBeats 每个步骤设计的轮次节拍数（固定 6 拍：先手发言、后手接应、先手回应、后手回应、先手补充、后手补充）
	MinBeats = 6
	// MaxBeats 每个步骤最多设计的轮次节拍数
	MaxBeats = 6

	// PeriodDay 白天时段
	PeriodDay = "day"
	// PeriodNight 夜晚时段
	PeriodNight = "night"
	// PeriodAny 昼夜通用（室内活动等）
	PeriodAny = "any"

	// CharacterLunar 事件人物：月华
	CharacterLunar = agentinfo.SpeakerLunar
	// CharacterCrystal 事件人物：琉璃
	CharacterCrystal = agentinfo.SpeakerCrystal

	// minMoodStrength 单次心情偏移的最小强度
	minMoodStrength = 0.05
	// maxMoodStrength 单次心情偏移的最大强度
	maxMoodStrength = 0.5
)
