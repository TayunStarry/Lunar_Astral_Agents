package llm

import "testing"

func TestEstimateRequestTokensCountsToolsAndHistory(t *testing.T) {
	small := estimateRequestTokens([]ChatMessage{{Role: "user", Content: "你好"}}, nil)
	if small <= 100 {
		t.Fatalf("至少要有基础开销，got %d", small)
	}
	bigMessages := []ChatMessage{
		{Role: "system", Content: string(make([]byte, 0))},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{
			{ID: "1", Function: ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.js"}`}},
		}},
		{Role: "tool", ToolCallID: "1", Name: "read_file", Content: "1234567890"},
	}
	tools := []ToolDefinition{{
		Type: "function",
		Function: ToolFunctionSchema{
			Name:        "read_file",
			Description: "读文件",
			Parameters:  ToolParameters{Type: "object", Properties: map[string]ToolParamProp{"path": {Type: "string", Description: "路径"}}},
		},
	}}
	withTools := estimateRequestTokens(bigMessages, tools)
	if withTools <= small {
		t.Fatalf("带工具和历史的请求应更大，got %d <= %d", withTools, small)
	}
	// 8k 窗口的小模型跑 9-10k 的规划请求：估算要能判出装不下。
	long := make([]ChatMessage, 0, 8)
	long = append(long, ChatMessage{Role: "system", Content: repeatRune('长', 6000)})
	long = append(long, ChatMessage{Role: "user", Content: repeatRune('目', 3000)})
	if need := estimateRequestTokens(long, tools); need <= 8192 {
		t.Fatalf("6k+3k 中文加工具应超过 8k，got %d", need)
	}
}

func repeatRune(r rune, n int) string {
	buf := make([]rune, n)
	for i := range buf {
		buf[i] = r
	}
	return string(buf)
}
