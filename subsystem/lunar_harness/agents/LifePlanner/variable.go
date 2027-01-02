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
	// submitToolName 分支事件模板的提交工具
	submitToolName = "submit_life_event"

	// modelTimeout 单次模板设计调用超时
	modelTimeout = 3 * time.Minute
	// attempts 总尝试次数（含首次）
	attempts = 3

	// MinNodes / MaxNodes 分支模板节点数量范围
	MinNodes = 5
	MaxNodes = 12
	// MinOptions / MaxOptions 单个决策节点的行动选项数量范围
	MinOptions = 2
	MaxOptions = 4
	// MaxDecisions 单次事件允许的最大决策深度
	MaxDecisions = 8
	// MinTerminalNodes / MinDecisionNodes 模板至少需要的结束节点与决策节点数量
	MinTerminalNodes = 2
	MinDecisionNodes = 3

	// MaxOptionMood / MaxOptionSatiety / MaxOptionCoins 单次行动效果绝对值上限
	MaxOptionMood    = 12
	MaxOptionSatiety = 25
	MaxOptionCoins   = 20
	// MaxSatiety 饱食度总上限（用于校验门槛）
	MaxSatiety = 100
	// MaxGuardCoins 星月币门槛上限（用于校验门槛）
	MaxGuardCoins = 999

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

	// TargetSelf / TargetOther 相对行动者的效果目标
	TargetSelf  = "self"
	TargetOther = "other"
	// TargetLunar / TargetCrystal 明确指定人格的效果目标
	TargetLunar   = "lunar"
	TargetCrystal = "crystal"
)
