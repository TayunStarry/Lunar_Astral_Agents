package MemoryOrganizer

// type.go 记忆整理的输入输出。
//
// 一个智能体承担两件事：
//   1. 相似条目整理：把一组描述同一件事的记录整理成若干条事实条目；
//   2. 超长正文处理：由模型自行决定「精简」还是「拆分成多条」，保证可入库。

// Result 一组相似条目的整理结果。
type Result struct {
	// Entries 整理后的条目；每条是一句完整事实
	Entries []string
	// Discard 整组没有可整理的明确正文
	Discard bool
	// Reason discard 的原因
	Reason string
}
