package Dialogue

// tool_forum.go 互助论坛工具执行器：结果同步回填。

import (
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// ForumFixedReply 互助论坛触发后的固定响应。
const ForumFixedReply = "月华等下就去论坛逛逛"

// ExecuteForum 把论坛需求交给互助论坛能力。
func ExecuteForum(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != forumType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+forumType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(forumScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请说明要在论坛里做什么", call.Handle))
	}
	if ForumRound == nil {
		return toolJSON(agentdispatch.Failure("互助论坛能力未接入", call.Handle))
	}
	text, err := ForumRound(call.Instruction, call.Handle)
	if err != nil {
		return toolJSON(agentdispatch.PartialFailure("论坛操作未完成："+err.Error(), strings.TrimSpace(text), call.Handle))
	}
	if strings.TrimSpace(text) == "" {
		text = ForumFixedReply
	}
	return toolJSON(agentdispatch.Success(text, call.Handle))
}
