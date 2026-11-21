package MemoryCondenser

// type.go 记忆精简的调用载体。

// Request 一次记忆精简请求。
type Request struct {
	// Text 待精简的记忆正文。
	Text string
	// Limit 字符上限（≤0 时用 DefaultLimit）。
	Limit int
}
