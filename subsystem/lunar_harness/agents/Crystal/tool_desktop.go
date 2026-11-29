package Crystal

// tool_desktop.go desktop 工具的执行器。
//
// 桌面操作需要索引链层编排（感知 → 规划 → 执行），执行函数由装配层通过
// wire.go 的 DesktopRun 注入；未注入时工具如实报告能力未接入。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// executeDesktop 把桌面任务交给注入的编排实现，并回传其结果。
func executeDesktop(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
	if call.Details {
		return agentdispatch.Success(desktopScope, nil)
	}
	if call.Instruction == "" {
		return agentdispatch.Failure("instruction 不能为空，请用自然语言说明要在桌面上做什么", nil)
	}
	if DesktopRun == nil {
		return agentdispatch.Failure("桌面操作能力未接入", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	taskCtx, cancel := context.WithTimeout(ctx, desktopTimeout)
	defer cancel()
	text, err := DesktopRun(taskCtx, call.Instruction)
	text = strings.TrimSpace(text)
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return agentdispatch.PartialFailure("桌面操作未完成："+err.Error(), text, nil)
	}
	if text == "" {
		text = "桌面操作已完成"
	}
	return agentdispatch.Success(text, nil)
}
