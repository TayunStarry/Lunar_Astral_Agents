package MemoryOrganizer

// type.go 记忆整理的输入与输出。
//
// 一个智能体承担三件事：
//  1. 批量标准化：把同一用户分区的一批记忆去重合并、拆分超长条目、丢弃无价值条目；
//  2. 超长兜底：把仅剩的一条超长正文精简或拆分成多条；
//  3. 轮转摘要：把本次移出近期窗口的全部内容压成一段简短、完整的上下文摘要。

// SummaryInput 摘要素材中的一条原始记录。
type SummaryInput struct {
	// Speaker 发言人展示名；只用于让模型理解对话关系，摘要正文不得出现该名字。
	Speaker string
	// Timestamp 原始发言时间（Unix 秒），<=0 表示未知。
	Timestamp int64
	// Content 原始正文（已剥离 `[用户: 昵称]: ` 前缀）。
	Content string
}

// BatchResult 一批记忆标准化后的结果。
type BatchResult struct {
	// Entries 最终保留的条目；允许有损压缩，单条独立可读即可。
	Entries []string
	// Dropped 被判定为无留存价值而丢弃的输入条目数（仅用于日志与统计）。
	Dropped int
}
