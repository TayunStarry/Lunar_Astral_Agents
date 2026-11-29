package Crystal

// tool_file.go file_edit / story 两个聚合工具的执行器。
//
// 两者都把自然语言任务连同句柄交给对应的文件类智能体，并原样回传结果摘要与句柄；
// 子智能体内部的模型调用统一走 protocol/agentbase，本文件不组装任何请求。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/agents/file/FileOperations"
	"LunarSubsystem/LunarHarness/agents/file/StoryWriter"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// executeFileEdit 驱动文件编辑子智能体完成任务。
func executeFileEdit(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
	if call.Details {
		return agentdispatch.Success(fileEditScope, nil)
	}
	if call.Instruction == "" {
		return agentdispatch.Failure("instruction 不能为空，请用自然语言说明要对文件做什么", call.Handle)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	taskCtx, cancel := context.WithTimeout(ctx, fileEditTimeout)
	defer cancel()
	result, err := FileOperations.Run(taskCtx, FileOperations.Request{
		Instruction:   agentdispatch.WithHandles(call.Instruction, call.Handle),
		Handles:       append([]string(nil), call.Handle...),
		WorkspaceRoot: workspaceRoot,
	})
	summary := strings.TrimSpace(result.Summary)
	if err != nil {
		if summary == "" {
			summary = err.Error()
		}
		return agentdispatch.PartialFailure("文件编辑未完成："+err.Error(), summary, handlesWithFallback(result.Handles, call.Handle))
	}
	if summary == "" {
		summary = "文件编辑已完成"
	}
	return agentdispatch.Success(summary, handlesWithFallback(result.Handles, call.Handle))
}

// executeStory 驱动故事创作子智能体完成任务。
func executeStory(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
	if call.Details {
		return agentdispatch.Success(storyScope, nil)
	}
	if call.Instruction == "" {
		return agentdispatch.Failure("instruction 不能为空，请用自然语言说明要写什么故事", call.Handle)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	taskCtx, cancel := context.WithTimeout(ctx, storyTimeout)
	defer cancel()
	result, err := StoryWriter.Run(taskCtx, StoryWriter.Request{
		Instruction:   agentdispatch.WithHandles(call.Instruction, call.Handle),
		Handles:       append([]string(nil), call.Handle...),
		WorkspaceRoot: workspaceRoot,
	})
	summary := strings.TrimSpace(result.Summary)
	if err != nil {
		if summary == "" {
			summary = err.Error()
		}
		return agentdispatch.PartialFailure("故事创作未完成："+err.Error(), summary, handlesWithFallback(result.Handles, call.Handle))
	}
	if summary == "" {
		summary = "故事创作已完成"
	}
	return agentdispatch.Success(summary, handlesWithFallback(result.Handles, call.Handle))
}

// handlesWithFallback 优先用子智能体实际涉及的句柄；为空时回退到本次输入句柄。
func handlesWithFallback(actual, input []string) []string {
	if len(actual) > 0 {
		return actual
	}
	return input
}
