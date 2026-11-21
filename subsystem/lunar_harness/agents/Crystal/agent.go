package Crystal

// agent.go 琉璃智能体入口：自然语言任务 → 工具循环 → 结果说明。
//
// 只负责两件事：调控配置文件、调用 LTPX 扩展应用。模型调用统一走
// protocol/agentbase，链不参与任何请求组装或流式解析。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	memory "LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// Run 执行一次琉璃任务。
func Run(ctx context.Context, req Request) (Result, error) {
	instruction := strings.TrimSpace(req.Instruction)
	if instruction == "" {
		return Result{}, errors.New("琉璃缺少任务描述")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = modelTimeout
	}
	base := agentbase.NewAgent(agentbase.AgentConfig{
		ID:                 AgentID,
		Label:              Role,
		Timeout:            timeout,
		MaxRounds:          maxRounds,
		MaxToolResultRunes: maxToolResultRunes,
	})
	loopResult, err := base.RunToolLoop(ctx, agentbase.ToolLoopRequest{
		Messages: buildMessages(instruction, req.History, req.Handles, req.Memory),
		Tools:    toolDefinitions(),
		Stream: agentbase.StreamRequest{
			Agent:       AgentID,
			Role:        Role,
			Timeout:     timeout,
			ReportTools: true,
		},
		Execute: executeTool,
	})
	if err != nil {
		if errors.Is(err, agentbase.ErrMaxRounds) {
			logger.Warn(Module, "琉璃在 %d 轮内没有完成任务", maxRounds)
			return Result{}, fmt.Errorf("琉璃在 %d 轮内没有完成任务", maxRounds)
		}
		return Result{}, err
	}
	summary := strings.TrimSpace(loopResult.Reply.Text)
	if summary == "" {
		summary = "琉璃已完成本次操作，但没有返回文字说明。"
	}
	// 说话人前缀由琉璃的产出统一带上，链与前端都不再拼接
	return Result{Summary: WithSpeakerPrefix(summary), Handles: req.Handles}, nil
}

// NoticeFailure 琉璃处理失败时的统一回执（自带说话人前缀，供调用方直接推送）。
func NoticeFailure() string {
	return WithSpeakerPrefix("琉璃这边没处理成功，稍后再试试。")
}

// WithSpeakerPrefix 给琉璃的发言补统一说话人前缀 `[用户: 琉璃]: `。
//
// 琉璃的实时产出与愿望到期提醒共用本函数，保证前缀只有一份生成实现。
func WithSpeakerPrefix(text string) string {
	return memory.WithSpeakerPrefix(SpeakerName, text)
}

// buildMessages 组装一次任务的完整入参：系统提示 → 运行时状态 → 我的相关记忆 → 会话历史 → 当前指令。
// 历史由调用方按统一聊天记录整理，这里只做角色与空正文过滤。
func buildMessages(instruction string, history []agentbase.Message, handles []string, memoryText string) []agentbase.Message {
	messages := make([]agentbase.Message, 0, 4+len(history))
	messages = append(messages, agentbase.Message{Role: "system", Content: systemPrompt(handles)})
	messages = append(messages, agentbase.Message{Role: "user", Content: prompts.RuntimeStatus()})
	if text := strings.TrimSpace(memoryText); text != "" {
		messages = append(messages, agentbase.Message{Role: "user", Content: "## 我的相关记忆\n\n" + text})
	}
	for _, message := range history {
		if message.Role != "user" && message.Role != "assistant" {
			continue
		}
		switch content := message.Content.(type) {
		case nil:
			continue
		case string:
			if strings.TrimSpace(content) == "" {
				continue
			}
		}
		messages = append(messages, message)
	}
	return append(messages, agentbase.Message{Role: "user", Content: instruction})
}

// systemPrompt 琉璃的系统提示；附带目标句柄。
func systemPrompt(handles []string) string {
	raw := agentbase.PromptText(promptFile)
	if strings.TrimSpace(raw) == "" {
		raw = "你是琉璃，只做两件事：调控 local_data/config 下的配置文件，以及调用 LTPX 扩展应用。只能通过工具操作，不要臆造结果。"
	}
	if len(handles) == 0 {
		return raw
	}
	return raw + "\n\n【目标句柄】" + strings.Join(handles, "、")
}

// executeTool 分派一次工具调用。
func executeTool(ctx context.Context, call agentbase.ToolCall) (string, bool, error) {
	args, err := agentbase.ParseToolArgs(call.Function.Arguments)
	if err != nil {
		return agentdispatch.Failure("参数不是合法 JSON: "+err.Error(), nil).JSON(), false, nil
	}
	switch call.Function.Name {
	case ToolConfigManage:
		return executeConfigManage(args).JSON(), false, nil
	case ToolUseTheProgram:
		return executeUseTheProgram(args).JSON(), false, nil
	case ToolFetchResources:
		return resourcehub.RunArgs(ctx, args).Text, false, nil
	default:
		return agentdispatch.Failure("未知工具 "+call.Function.Name, nil).JSON(), false, nil
	}
}
