package Dialogue

// tool_qq.go 通讯桥接工具执行器：向 QQ 群 / 好友发送内容。

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ExecuteQQSend 把发送需求交给通讯桥接子智能体。
func ExecuteQQSend(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != qqSendType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+qqSendType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(qqSendScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请说明发给谁、发什么", call.Handle))
	}
	if !DialogueBridging.Ready() {
		return toolJSON(agentdispatch.Failure("QQ 未就绪：暂时无法向 QQ 发送数据", nil))
	}
	instruction := agentdispatch.WithHandles(call.Instruction, call.Handle)
	text, err := DialogueBridging.Run(instruction)
	return toolJSON(networkExploreResult(agentinfo.NameDialogueBridging, text, err, call.Handle))
}
