package Dialogue

// tool_web.go 联网检索工具执行器：检索子智能体当场返回摘要。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// ExecuteWeb 执行一次网页检索。
func ExecuteWeb(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != webType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+webType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(webScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请用自然语言说明要查什么", nil))
	}
	if WebSearch == nil {
		return toolJSON(agentdispatch.Failure("【网页检索失败】检索能力未接入", nil))
	}
	// 检索子智能体开始工作：由工具分派点上报，演绎内部的检索不会走到这里。
	agentstatus.Push(agentstatus.Searching)
	text, err := WebSearch(call.Instruction)
	agentstatus.Push(agentstatus.Thinking)
	return toolJSON(networkExploreResult("网页检索", text, err, nil))
}

// networkExploreResult 统一整理子智能体的结果与失败信息。
func networkExploreResult(label, text string, err error, handles []string) agentdispatch.Result {
	if err != nil {
		if strings.TrimSpace(text) != "" {
			return agentdispatch.PartialFailure("【"+label+"失败】"+err.Error(), text, handles)
		}
		return agentdispatch.Failure("【"+label+"失败】"+err.Error(), handles)
	}
	if strings.TrimSpace(text) == "" {
		text = label + "已完成"
	}
	return agentdispatch.Success(text, handles)
}
