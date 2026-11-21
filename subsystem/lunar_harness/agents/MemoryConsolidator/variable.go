package MemoryConsolidator

// variable.go 记忆整合智能体的标识、提示词、工具名与调用参数。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 推理实况、数据导出与失败上报共用的智能体标识。
	AgentID = "memory_consolidator"
	// modelRole 实况角色标签。
	modelRole = agentinfo.NameMemoryConsolidator
	// promptRole 生活体系人格提示词。
	promptRole = "lifeRole.md"

	// mergeToolName 提交整合结果（合并后的正文）。
	mergeToolName = "submit_merged_memory"
	// discardToolName 提交舍弃决定（整组没有可整理的明确正文）。
	discardToolName = "discard_memories"

	// taskPrompt 整合任务说明：一组高度相似的聊天记录整合成一条。
	// 结果必须通过工具提交；没有可整理正文时调用舍弃工具，禁止用正文代替工具调用。
	taskPrompt = "你是记忆整合助手。下面几条聊天记录在语义上高度相似，" +
		"请把它们整合成一条新的聊天记录：去掉重复表述，保留全部独立事实" +
		"（人名、时间、地点、数字、偏好、结论都要留下），不要添加原文没有的信息。" +
		"合并结果写成一段连续正文：不要分点、不要标题、不要引用块、不要空行。" +
		"必须调用工具提交结果：有可整理的明确正文时调用 " + mergeToolName + "，" +
		"把这组记录原本就没有可整理的明确正文（例如纯表情、纯符号、纯噪声碎片）时调用 " + discardToolName + " 并说明理由。" +
		"不要用正文输出，不要输出条号、列表、标题、解释或 JSON。"

	// modelTimeout 单次整合调用超时。
	modelTimeout = 60 * time.Second
	// consolidationAttempts 整合总尝试次数（含首次）：失败后重试 2 次。
	consolidationAttempts = 3
)
