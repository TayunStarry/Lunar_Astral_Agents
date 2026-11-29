package Dialogue

// tool_push_message.go 主动推送工具执行器：在回合中向前端补发一条正式消息。
//
// 推送出口与人格终稿完全一致（先 TTS、再补名字前缀），由装配层注入。

import (
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// ExecutePushMessage 把一条正文推给前端。
func ExecutePushMessage(args map[string]any) (result ToolResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = toolJSON(agentdispatch.Failure("消息推送异常："+toText(recovered), nil))
		}
	}()
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != pushTypeMessage {
		return toolJSON(agentdispatch.Failure("type 只能取 "+pushTypeMessage, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(pushScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请写要推送的正文", nil))
	}
	if PushMessage == nil {
		return toolJSON(agentdispatch.Failure("消息推送能力未接入", nil))
	}
	if err := PushMessage(call.Instruction); err != nil {
		return toolJSON(agentdispatch.PartialFailure("消息没能推送出去："+err.Error(), "", nil))
	}
	return toolJSON(agentdispatch.Success("已经推送到前端。", nil))
}
