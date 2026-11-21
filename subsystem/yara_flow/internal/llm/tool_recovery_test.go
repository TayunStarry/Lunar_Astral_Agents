package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func recoveryTools() []ToolDefinition {
	return []ToolDefinition{
		{Type: "function", Function: ToolFunctionSchema{Name: "resume_work_task"}},
		{Type: "function", Function: ToolFunctionSchema{Name: "life_status"}},
	}
}

// 用户抓到的真实畸形形态：content 里是 <think> + 带 delta.tool_calls 的 JSON。
func TestNormalizeRecoversEmbeddedToolCalls(t *testing.T) {
	content := "<think>\n先看看任务状态\n</think>\n" +
		`{"index":0,"finish_reason":"tool_calls","delta":{"role":"assistant","content":null,"tool_calls":[{"id":"call_x","index":0,"type":"function","function":{"name":"resume_work_task","arguments":"{}"}}]}}`
	resp := &ToolCallResponse{Content: content, FinishReason: "tool_calls"}
	normalized, err := normalizeToolCallResponse(resp, recoveryTools(), "zhipu", "glm-z1-flash")
	if err != nil {
		t.Fatalf("normalize error: %v", err)
	}
	if len(normalized.ToolCalls) != 1 {
		t.Fatalf("tool_calls=%d", len(normalized.ToolCalls))
	}
	if normalized.ToolCalls[0].Function.Name != "resume_work_task" {
		t.Fatalf("call=%+v", normalized.ToolCalls[0])
	}
	if normalized.Content != "" {
		t.Fatalf("content should be cleared, got %q", normalized.Content)
	}
	if normalized.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason=%q", normalized.FinishReason)
	}
}

// 无 think、多个调用、arguments 是对象：都要能恢复。
func TestNormalizeRecoversMultipleCallsWithObjectArguments(t *testing.T) {
	content := `{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[` +
		`{"id":"call_a","type":"function","function":{"name":"resume_work_task","arguments":{}}},` +
		`{"id":"call_b","type":"function","function":{"name":"life_status","arguments":{"seconds":30}}}` +
		`]}}`
	normalized, err := normalizeToolCallResponse(&ToolCallResponse{Content: content, FinishReason: "tool_calls"}, recoveryTools(), "test", "test-model")
	if err != nil {
		t.Fatalf("normalize error: %v", err)
	}
	if len(normalized.ToolCalls) != 2 {
		t.Fatalf("tool_calls=%d", len(normalized.ToolCalls))
	}
	if normalized.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("args=%q", normalized.ToolCalls[0].Function.Arguments)
	}
	if normalized.ToolCalls[1].Function.Arguments != `{"seconds":30}` {
		t.Fatalf("args=%q", normalized.ToolCalls[1].Function.Arguments)
	}
}

// 非流式 OpenAI 兼容响应：content 里内嵌调用，业务层拿到的是标准 ToolCalls。
func TestOpenAINonStreamRecoversEmbeddedCalls(t *testing.T) {
	content := "<think>思考</think>\n" +
		`{"tool_calls":[{"id":"call_x","name":"resume_work_task","arguments":{}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role":       "assistant",
					"content":    content,
					"tool_calls": []any{},
				},
			}},
		})
	}))
	defer srv.Close()

	provider := NewOpenAIProvider(ProviderConfig{
		BaseURL:      srv.URL,
		Model:        "test-model",
		ProviderName: "test",
		MaxRetries:   0,
		Timeout:      5,
	})
	resp, err := provider.ChatWithTools([]ChatMessage{{Role: "user", Content: "hi"}}, recoveryTools())
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "resume_work_task" {
		t.Fatalf("calls=%+v", resp.ToolCalls)
	}
	if resp.Content != "" || resp.FinishReason != "tool_calls" {
		t.Fatalf("resp=%+v", resp)
	}
}

// 流式 OpenAI 兼容响应：tool_calls 为空但 content 里带完整 JSON，也要恢复。
func TestOpenAISSEStreamRecoversEmbeddedCalls(t *testing.T) {
	content := `<think>思考</think>{"tool_calls":[{"id":"call_x","type":"function","function":{"name":"resume_work_task","arguments":"{}"}}]}`
	escaped, _ := json.Marshal(content)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Join([]string{
			`data: {"choices":[{"index":0,"delta":{"content":` + string(escaped) + `},"finish_reason":null}]}`,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
			``,
		}, "\n"))
	}))
	defer srv.Close()

	provider := NewOpenAIProvider(ProviderConfig{
		BaseURL:      srv.URL,
		Model:        "test-model",
		ProviderName: "test",
		MaxRetries:   0,
		Timeout:      5,
	})
	resp, err := provider.ChatWithTools([]ChatMessage{{Role: "user", Content: "hi"}}, recoveryTools())
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "resume_work_task" {
		t.Fatalf("calls=%+v", resp.ToolCalls)
	}
}

// Anthropic 的 tool_use 也走同一个归一入口。
func TestNormalizeAnthropicToolUse(t *testing.T) {
	content := `{"tool_calls":[{"id":"call_x","type":"function","function":{"name":"resume_work_task","arguments":"{}"}}]}`
	normalized, err := normalizeToolCallResponse(&ToolCallResponse{Content: content, FinishReason: "tool_use"}, recoveryTools(), "anthropic", "claude")
	if err != nil {
		t.Fatalf("normalize error: %v", err)
	}
	if normalized.FinishReason != "tool_calls" || len(normalized.ToolCalls) != 1 {
		t.Fatalf("resp=%+v", normalized)
	}
}

// 没有可恢复内容时仍然报协议异常，交给上层重试/降级。
func TestNormalizeProtocolAnomalyWithoutRecoverableContent(t *testing.T) {
	_, err := normalizeToolCallResponse(&ToolCallResponse{Content: "我想了一下", FinishReason: "tool_calls"}, recoveryTools(), "test", "test-model")
	if err == nil {
		t.Fatal("expected protocol error")
	}
}
