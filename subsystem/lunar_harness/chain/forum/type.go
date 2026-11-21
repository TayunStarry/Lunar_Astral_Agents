package forum

// type.go 论坛链的类型定义。

import (
	"context"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// RunResult 一轮论坛执行结果。
type RunResult struct {
	// Text 论坛返回的自然语言答复。
	Text string
	// Activity 统一格式的运行时标题。
	Activity string
}

// memoryLoader 从记忆库召回论坛经历。
type memoryLoader func(context.Context, string) string

// memoryWriter 写入一条论坛记忆。
type memoryWriter func(context.Context, memory.ContextRecord) error
