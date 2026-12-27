package Dialogue

// tool_watch.go 观影工具执行器：在 B 站搜索并随机看一条视频的随机一分钟，把结果交给模型。
//
// 与网页一样是同步工具：切片理解后的文本与句柄作为工具结果回填，
// 由月华自己在回合里说给琉璃听。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// WatchRound 观影执行入口（由装配层注入）。
var WatchRound func(ctx context.Context, instruction string) (string, error)

// WatchHandle 按已有视频句柄观看（由装配层注入）：句柄已有切片描述时直接复用，
// 不再搜索或重复下载；没有描述时才走标准观看流程。
var WatchHandle func(ctx context.Context, handle string) (string, error)

// ExecuteWatch 执行一次观影并回填结果。
func ExecuteWatch(ctx context.Context, args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(watchScope, nil))
	}
	if len(call.Handle) > 0 {
		if WatchHandle == nil {
			return toolJSON(agentdispatch.Failure("观影能力未接入", call.Handle))
		}
		text, err := WatchHandle(ctx, call.Handle[0])
		if err != nil {
			return toolJSON(agentdispatch.PartialFailure("这次没看成："+err.Error(), "", call.Handle))
		}
		return toolJSON(agentdispatch.Success(strings.TrimSpace(text), call.Handle))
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
