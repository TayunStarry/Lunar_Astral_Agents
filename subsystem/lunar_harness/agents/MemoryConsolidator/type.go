package MemoryConsolidator

// type.go 记忆整合智能体的入参与结果。

// Request 一组待整合的高度相似聊天记录（正文）。
type Request struct {
	Contents []string
}

// Result 整合结果：要么是整合后的单条正文，要么是「整组无可整理正文」的舍弃决定。
type Result struct {
	// Content 整合后的单条聊天记录正文（Discard 为 false 时有效）。
	Content string
	// Discard 为 true 表示模型判定这组记录没有可整理的明确正文，应由调用方删除整组。
	Discard bool
	// Reason 舍弃理由（Discard 为 true 时由模型通过工具参数提交）。
	Reason string
}
