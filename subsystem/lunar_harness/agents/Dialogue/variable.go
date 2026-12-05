package Dialogue

// variable.go 对话者的常量集中管理。

import "LunarSubsystem/LunarHarness/protocol/agentinfo"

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
	// ToolPerform 演绎（分镜绘制）
	ToolPerform = "perform"
	// ToolForum 互助论坛
	ToolForum = "forum"
	// ToolWeb 联网检索
	ToolWeb = "web"
	// ToolQQSend 通讯桥接
	ToolQQSend = "qq_send"
	// ToolWish 愿望管理
	ToolWish = "wish"
	// ToolDiary 双人格共享日记
	ToolDiary = "diary"
	// ToolPushMessage 主动向前端推送消息
	ToolPushMessage = "push_message"
	// ToolWatch 观影（B 站挑片、看一段再聊观感）
	ToolWatch = "watch"
)

// 单分支工具的 type 取值。
const (
	// paintType 绘画创作
	paintType = "paint"
	// singType 音乐创作
	singType = "sing"
	// screenshotType 屏幕截图
	screenshotType = "screenshot"
	// performType 演绎
	performType = "perform"
	// forumType 互助论坛
	forumType = "forum"
	// webType 网页检索
	webType = "search"
	// qqSendType 通讯桥接发送
	qqSendType = "send"
	// pushTypeMessage 主动推送一条文本消息
	pushTypeMessage = "message"
	// watchType 观影
	watchType = "watch"

	// wishTypeWrite 记录 / 改写 / 删除愿望
	wishTypeWrite = "write_wish"
	// wishTypeComplete 标记愿望完成
	wishTypeComplete = "wish_complete"
)
