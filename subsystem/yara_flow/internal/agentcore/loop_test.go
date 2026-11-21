package agentcore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"YaraFlow/internal/llm"
)

// scriptedProvider 按顺序返回预设响应，并记录每次请求的上下文。
type scriptedProvider struct {
	responses []*llm.ToolCallResponse
	calls     [][]llm.ChatMessage
	tools     [][]string // 每次请求收到的工具名
	err       error
}

func (p *scriptedProvider) Chat([]llm.ChatMessage) (string, error) { return "", nil }
func (p *scriptedProvider) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{}, nil
}
func (p *scriptedProvider) ChatWithTools(messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.calls = append(p.calls, append([]llm.ChatMessage(nil), messages...))
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	p.tools = append(p.tools, names)
	if p.err != nil {
		return nil, p.err
	}
	if len(p.responses) == 0 {
		return &llm.ToolCallResponse{}, nil
	}
	resp := p.responses[0]
	p.responses = p.responses[1:]
	return resp, nil
}

func toolCall(id, name string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunction{Name: name, Arguments: "{}"}}
}

func TestRunTurnExecutesToolsThenCompletes(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "search")}, PromptTokens: 10, CompletionTokens: 5},
		{Content: "  做完了  ", PromptTokens: 7, CompletionTokens: 3},
	}}
	var executed []string
	res, err := RunTurn(context.Background(), provider, []llm.ChatMessage{{Role: "user", Content: "查一下"}}, nil,
		func(_ context.Context, call llm.ToolCall, _ int) (string, error) {
			executed = append(executed, call.Function.Name)
			return "结果", nil
		}, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopCompleted || res.Content != "做完了" {
		t.Fatalf("应以 completed 结束: %+v", res)
	}
	if res.Steps != 2 || res.ToolCalls != 1 || res.Tokens != 25 {
		t.Fatalf("计数不对: %+v", res)
	}
	if len(executed) != 1 || executed[0] != "search" {
		t.Fatalf("工具执行记录不对: %v", executed)
	}
	// 第二个请求应看到 assistant(tool_calls) + tool 结果两条。
	if len(provider.calls[1]) != 3 {
		t.Fatalf("回填消息数不对: %+v", provider.calls[1])
	}
	if provider.calls[1][1].Role != "assistant" || provider.calls[1][2].Role != "tool" {
		t.Fatalf("回填顺序不对: %+v", provider.calls[1])
	}
	if len(res.Messages) != 3 {
		t.Fatalf("返回的上下文应包含回填消息: %+v", res.Messages)
	}
}

func TestRunTurnToolErrorBecomesResult(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "boom")}},
		{Content: "失败了"},
	}}
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) {
			return "", errors.New("上游 500")
		}, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopCompleted {
		t.Fatalf("工具失败不应结束回合: %+v", res)
	}
	toolMsg := res.Messages[len(res.Messages)-1]
	if toolMsg.Role != "tool" || !strings.Contains(toolMsg.Content, "Error:") || !strings.Contains(toolMsg.Content, "上游 500") {
		t.Fatalf("工具错误应转成结构化结果: %+v", toolMsg)
	}
}

func TestRunTurnMaxToolsKeepsProtocolValid(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a"), toolCall("c2", "b")}},
		{Content: "收尾"},
	}}
	executed := 0
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) {
			executed++
			return "ok", nil
		}, TurnOptions{MaxTools: 1})
	if err != nil {
		t.Fatal(err)
	}
	if executed != 1 || res.ToolCalls != 1 {
		t.Fatalf("超出上限应只执行 1 次: executed=%d %+v", executed, res)
	}
	if res.StopReason != StopCompleted {
		t.Fatalf("被拦下后模型收尾，应以 completed 结束: %+v", res)
	}
	// 被上限拦下的调用也要有配对的 tool 消息。
	if len(res.Messages) != 3 || res.Messages[2].Role != "tool" || !strings.Contains(res.Messages[2].Content, "上限") {
		t.Fatalf("被拦下的调用应有提示: %+v", res.Messages)
	}
}

func TestRunTurnStopsAtMaxSteps(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{ToolCalls: []llm.ToolCall{toolCall("c2", "a")}},
		{Content: "不该走到这里"},
	}}
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{MaxSteps: 2, MaxTools: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 2 || res.ToolCalls != 2 || res.StopReason != StopMaxSteps {
		t.Fatalf("应在第 2 步停止: %+v", res)
	}
	if res.Content != "" {
		t.Fatalf("未完成不应产出正文: %q", res.Content)
	}
}

// 每步重新解析工具面：插件/发现类工具注入后，下一步就能用上。
func TestRunTurnResolvesToolsPerStep(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{Content: "完"},
	}}
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{
			ResolveTools: func(step int) []llm.ToolDefinition {
				if step == 1 {
					return []llm.ToolDefinition{{Type: "function", Function: llm.ToolFunctionSchema{Name: "a"}}}
				}
				return []llm.ToolDefinition{
					{Type: "function", Function: llm.ToolFunctionSchema{Name: "a"}},
					{Type: "function", Function: llm.ToolFunctionSchema{Name: "b"}},
				}
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopCompleted {
		t.Fatalf("应正常收尾: %+v", res)
	}
	// provider 收到的工具面必须来自对应步的 resolve。
	if len(provider.tools) != 2 {
		t.Fatalf("应请求两次，实际 %d", len(provider.tools))
	}
	if strings.Join(provider.tools[0], ",") != "a" || strings.Join(provider.tools[1], ",") != "a,b" {
		t.Fatalf("每步应使用当步解析出的工具面: %v", provider.tools)
	}
}

// 入口策略可以在一步结束后注入追问消息、跳过本轮工具，并继续下一步。
func TestRunTurnStepRetryInjectsMessagesWithoutTools(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{Content: "收尾"},
	}}
	executed := 0
	step := 0
	res, err := RunTurn(context.Background(), provider, []llm.ChatMessage{{Role: "user", Content: "开始"}}, nil,
		func(context.Context, llm.ToolCall, int) (string, error) {
			executed++
			return "ok", nil
		},
		TurnOptions{
			OnResponse: func(step int, resp *llm.ToolCallResponse, _ []llm.ChatMessage) StepDecision {
				if step == 1 && len(resp.ToolCalls) > 0 {
					return StepDecision{Action: StepRetry, Messages: []llm.ChatMessage{
						{Role: "assistant", Content: "先别调工具"},
						{Role: "user", Content: "换个说法"},
					}}
				}
				return StepDecision{}
			},
			OnStepStart: func(s int) { step = s },
		})
	if err != nil {
		t.Fatal(err)
	}
	if executed != 0 {
		t.Fatalf("重试步不应执行工具，实际 %d 次", executed)
	}
	if res.StopReason != StopCompleted || res.Steps != 2 || step != 2 {
		t.Fatalf("重试后应进入下一步并正常收尾: %+v step=%d", res, step)
	}
	if len(provider.calls[1]) != 3 || provider.calls[1][1].Content != "先别调工具" {
		t.Fatalf("下一步应看到注入的追问消息: %+v", provider.calls[1])
	}
}

// 请求前可以改写上下文，也可以直接拒绝（不花模型调用）。
func TestRunTurnBeforeStepRewritesAndRejects(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{Content: "不该请求"},
	}}
	res, err := RunTurn(context.Background(), provider, []llm.ChatMessage{{Role: "user", Content: "原始"}}, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{
			BeforeStep: func(step int, _ []llm.ChatMessage) ([]llm.ChatMessage, StepDecision) {
				if step == 1 {
					return []llm.ChatMessage{{Role: "user", Content: "改写后的上下文"}}, StepDecision{}
				}
				return nil, StepDecision{Action: StepFinish, Reason: StopBlocked}
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(provider.calls) != 1 || provider.calls[0][0].Content != "改写后的上下文" {
		t.Fatalf("第一步应使用改写后的上下文: %+v", provider.calls)
	}
	if res.StopReason != StopBlocked || res.Steps != 1 {
		t.Fatalf("拒绝应记 blocked 且不计步: %+v", res)
	}
}

// 步结束也可以往下一步注入消息：等待唤醒、中途 steer 都走这里。
func TestRunTurnStepEndInjectsMessages(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{ // 模拟工具步
			toolCall("c1", "a")}},
		{Content: "收尾"},
	}}
	injected := 0
	res, err := RunTurn(context.Background(), provider, []llm.ChatMessage{{Role: "user", Content: "开始"}}, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{
			OnStepEnd: func(step int, _ []llm.ChatMessage) StepDecision {
				if step != 1 || injected > 0 {
					return StepDecision{}
				}
				injected++
				return StepDecision{Action: StepRetry, Messages: []llm.ChatMessage{
					{Role: "user", Content: "刚收到一条新消息"},
				}}
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopCompleted || res.Steps != 2 {
		t.Fatalf("注入后应进入下一步并收尾: %+v", res)
	}
	if len(provider.calls[1]) != 4 || provider.calls[1][3].Content != "刚收到一条新消息" {
		t.Fatalf("下一步应看到注入的消息: %+v", provider.calls[1])
	}
}

// 入口策略可以直接结束回合（卡死/降级），不再请求模型。
func TestRunTurnStepFinishStopsTurn(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{Content: "不该走到这里"},
	}}
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{
			OnResponse: func(step int, _ *llm.ToolCallResponse, _ []llm.ChatMessage) StepDecision {
				return StepDecision{Action: StepFinish, Reason: StopGuard}
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 1 || res.StopReason != StopGuard {
		t.Fatalf("应一步结束并记 guard: %+v", res)
	}
	if len(provider.calls) != 1 {
		t.Fatalf("结束后不应再请求模型，实际 %d 次", len(provider.calls))
	}
}

// 工具执行完、步结束时也能收尾（护栏硬停），不必再多请求一轮。
func TestRunTurnStepEndCanFinish(t *testing.T) {
	provider := &scriptedProvider{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{toolCall("c1", "a")}},
		{Content: "不该走到这里"},
	}}
	res, err := RunTurn(context.Background(), provider, nil, nil,
		func(context.Context, llm.ToolCall, int) (string, error) { return "ok", nil },
		TurnOptions{
			OnStepEnd: func(step int, _ []llm.ChatMessage) StepDecision {
				if step == 1 {
					return StepDecision{Action: StepFinish, Reason: StopGuard}
				}
				return StepDecision{}
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 1 || res.StopReason != StopGuard || res.ToolCalls != 1 {
		t.Fatalf("应在工具步结束时收尾: %+v", res)
	}
	if len(provider.calls) != 1 {
		t.Fatalf("不应再请求模型，实际 %d 次", len(provider.calls))
	}
}

func TestRunTurnPropagatesProviderError(t *testing.T) {
	provider := &scriptedProvider{err: errors.New("连接失败")}
	if _, err := RunTurn(context.Background(), provider, nil, nil, nil, TurnOptions{}); err == nil {
		t.Fatal("provider 错误应向上传播")
	}
}
