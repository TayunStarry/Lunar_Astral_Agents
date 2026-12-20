package httpapi

import "context"

var validRoles = []string{"user", "assistant", "system"}

// CondenseMemoryFunc 超长记忆正文的精简实现；由装配层注入记忆精简智能体。
var CondenseMemoryFunc func(ctx context.Context, text string, limit int) (string, error)
