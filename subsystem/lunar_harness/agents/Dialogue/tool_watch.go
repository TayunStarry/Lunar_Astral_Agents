package Dialogue

// tool_watch.go 观影工具执行器：去 B 站挑一条视频，看一段，把结果交给模型。
//
// 与论坛、网页一样是同步工具：观看的内容、句柄与观感作为工具结果回填，
// 由月华自己在回合里说给琉璃听；这条链路不向任何外部会话推送消息。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// WatchRound 观影执行入口（由装配层注入）。
var WatchRound func(ctx context.Context, instruction string) (string, error)

// ExecuteWatch 执行一次观影并回填结果。
func ExecuteWatch(ctx context.Context, args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != watchType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+watchType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(watchScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请说明想看什么", call.Handle))
	}
	if WatchRound == nil {
		return toolJSON(agentdispatch.Failure("观影能力未接入", call.Handle))
	}
	text, err := WatchRound(ctx, call.Instruction)
	if err != nil {
		return toolJSON(agentdispatch.PartialFailure("这次没看成："+err.Error(), strings.TrimSpace(text), call.Handle))
	}
	return toolJSON(agentdispatch.Success(strings.TrimSpace(text), call.Handle))
}
