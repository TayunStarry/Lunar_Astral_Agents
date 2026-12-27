package Dialogue

// variable.go 对话者的常量集中管理。

import (
	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 共享基座标识：工具注册与上下文导出按它归属，不随人格变化
	AgentID = "dialogue"
	// AgentIDLunar 月华回合的智能体标识：引擎按它保存月华自己的 KV 上下文快照
	AgentIDLunar = "lunar"
	// Role 推理实况、工具目录与数据导出共用的显示名
	Role = agentinfo.NameDialogue
	// LoggerModule 日志分类（沿用对话者既有分类）
	LoggerModule = "Dialogue"
	// retryLoopAttempts 模型输出陷入重复时，单次调用的额外重试次数
	retryLoopAttempts = 1
)

// 工具名：一个能力一个工具，避免再把互不相关的能力塞进同一个聚合工具。
const (
	// ToolFetchResources 统一资源工具名
	ToolFetchResources = "fetch_resources"
	// ToolPaint 绘画创作
	ToolPaint = "paint"
	// ToolSing 音乐创作
	ToolSing = "sing"
	// ToolScreenshot 屏幕截图
	ToolScreenshot = "screenshot"
	// ToolWeb 联网检索
	ToolWeb = "web"
	// ToolQQSend 通讯桥接
	ToolQQSend = "qq_send"
	// ToolWatch 观影（B 站挑片、看一段再聊观感）
	ToolWatch = "watch"
)

// 音乐聚合工具的分支取值（与 Musician 的创作模式一一对应）。
const (
	singSongType = Musician.ModeSong
	singMVType   = Musician.ModeMV
)
