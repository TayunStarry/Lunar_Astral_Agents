package file

// loop.go 工具型智能体共用的工具推理循环。
// 它不是智能体本身：每个智能体包只声明自己的 AgentID、角色、提示词与工具，
// 再调用这里完成模型调用、工具回填、轮次上限与失败上报。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Run 执行一次工具推理循环。
func Run(ctx context.Context, req Request) (summary string, err error) {
	maxRounds := req.MaxRounds
	if maxRounds <= 0 {
		maxRounds = defaultMaxRounds
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	base := agentbase.NewAgent(agentbase.AgentConfig{
		ID:                 req.AgentID,
		Label:              req.Role,
		MaxRounds:          maxRounds,
		MaxToolResultRunes: -1,
	})
	buildStream := func(messages []agentbase.Message, tools []agentbase.ToolDefinition) agentbase.StreamRequest {
		if len(tools) == 0 {
			tools = nil
		}
		request := agentbase.StreamRequest{
			Agent:       req.AgentID,
			Role:        req.Role,
			Timeout:     timeout,
			ReportTools: true,
			Messages:    messages,
			Tools:       tools,
		}
		// 思考默认开启；只有纯工具执行的成员显式关闭。
		if req.DisableThinking {
			request.Extra = agentbase.NoThinkingExtra()
		}
		return request
	}
	result, runErr := base.RunToolLoop(ctx, agentbase.ToolLoopRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: req.SystemPrompt},
			{Role: "user", Content: req.Instruction},
		},
		Tools: req.Tools,
		Call: func(ctx context.Context, _ int, messages []agentbase.Message, tools []agentbase.ToolDefinition) (agentbase.Reply, error) {
			return base.Stream(ctx, buildStream(messages, tools))
		},
		Execute: func(_ context.Context, call agentbase.ToolCall) (string, bool, error) {
			args, parseErr := agentbase.ParseToolArgs(call.Function.Arguments)
			if parseErr != nil {
				return toolJSON(map[string]any{"error": "参数不是合法 JSON"}), false, nil
			}
			outcome, done, execErr := req.Handler(call.Function.Name, args)
			if execErr != nil {
				return toolJSON(map[string]any{"error": execErr.Error()}), false, nil
			}
			content := strings.TrimSpace(outcome.JSON)
			if content == "" {
				content = toolJSON(map[string]any{"summary": outcome.Summary})
			}
			return agentbase.TruncateRunes(content, maxToolResultRunes), done, nil
		},
	})
	if runErr != nil {
		return "", runErr
	}
	return strings.TrimSpace(result.Reply.Text), nil
}

// toolJSON 把值序列化为 JSON 文本。
func toolJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(raw)
}
