package tool

import "strings"

// localChatScope 返回本地私聊的存储作用域。
// 本地会话 GroupID 为空，用 session_id 作为消息/记忆/任务作用域。
func localChatScope(ctx *BuiltinToolContext) (string, bool) {
	if ctx == nil || strings.TrimSpace(ctx.GroupID) != "" {
		return "", false
	}
	sessionID := strings.TrimSpace(ctx.SessionID)
	if strings.HasPrefix(sessionID, "local:") {
		return sessionID, true
	}
	return "", false
}

// taskScope 群聊用 GroupID，本地私聊用本地会话作用域。
func taskScope(ctx *BuiltinToolContext) string {
	if ctx == nil {
		return ""
	}
	if scope, ok := localChatScope(ctx); ok {
		return scope
	}
	return strings.TrimSpace(ctx.GroupID)
}
