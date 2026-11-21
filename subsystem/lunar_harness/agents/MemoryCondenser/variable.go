package MemoryCondenser

// variable.go 记忆精简智能体的标识与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况与数据导出共用的智能体标识。
	AgentID = "memory_condenser"
	// modelRole 实况角色标签。
	modelRole = agentinfo.NameMemoryCondenser
	// DefaultLimit 未指定上限时的默认字符数（与记忆库内容管理一致）。
	DefaultLimit = 512
	// taskPrompt 精简任务说明：保留事实、去掉冗余，输出单段纯正文。
	taskPrompt = "你是记忆精简助手。在不改变原意的前提下，把用户给出的记忆正文压缩到指定字符数以内：" +
		"保留全部独立事实（人名、时间、地点、数字、偏好、结论），去掉重复表述、铺陈、口语填充与冗余修饰；" +
		"不添加原文没有的信息，输出一段连续正文，不要 Markdown 标题、列表、引用块或空行。" +
		"只输出精简后的正文，不要标题、解释、说明或前后缀，也不要用省略号糊掉事实。"
	// modelTimeout 单次精简调用超时。
	modelTimeout = 60 * time.Second
	// attempts 精简总尝试次数（含首次）。
	attempts = 3
	// toolName 提交精简结果的唯一工具。
	toolName = "submit_condensed_text"
)
