package Dialogue

// tool_perform.go 演绎工具执行器：把故事交给后台分镜任务。
//
// 受理即返回，逐镜绘制由 Tick 体系推进；执行能力由装配层注入。

import (
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// StoryboardFixedReply 演绎触发后的固定响应。
const StoryboardFixedReply = "月华这就把这段故事演绎成分镜"

// ExecutePerform 提交演绎任务并回填受理回执。
func ExecutePerform(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != performType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+performType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(performScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请说明要演绎哪段故事", call.Handle))
	}
	if SubmitStoryboard == nil {
		return toolJSON(agentdispatch.Failure("演绎能力未接入", call.Handle))
	}
	text, err := SubmitStoryboard(call.Instruction, call.Handle)
	if err != nil {
		return toolJSON(agentdispatch.PartialFailure("演绎提交失败："+err.Error(), strings.TrimSpace(text), call.Handle))
	}
	if strings.TrimSpace(text) == "" {
		text = StoryboardFixedReply
	}
	return toolJSON(agentdispatch.Success(text, call.Handle))
}
