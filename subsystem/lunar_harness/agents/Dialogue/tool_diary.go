package Dialogue

// tool_diary.go 共享日记工具执行器：与琉璃共用同一份日记分组。

import (
	"context"

	"LunarSubsystem/LunarHarness/agents/Diary"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// ExecuteDiary 按月华身份读写共享日记。
func ExecuteDiary(ctx context.Context, args map[string]any) (result ToolResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = toolJSON(agentdispatch.Failure("日记执行异常："+toText(recovered), nil))
		}
	}()
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	return toolJSON(Diary.Execute(ctx, agentinfo.SpeakerLunar, call))
}
