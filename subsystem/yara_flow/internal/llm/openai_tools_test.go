package llm

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 复现用户抓到的流式形态：finish_reason=tool_calls，tool_calls 只在 delta 里分片到达。
func TestParseSSEToolStreamAssemblesArguments(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":"call_abc","type":"function","function":{"name":"life_status","arguments":""}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"seconds\":"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"30}"}}]},"finish_reason":null}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	resp, err := parseSSEToolStream([]byte(body))
	if err != nil {
		t.Fatalf("parseSSEToolStream error: %v", err)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason=%q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool_calls=%d", len(resp.ToolCalls))
	}
	call := resp.ToolCalls[0]
	if call.ID != "call_abc" || call.Function.Name != "life_status" {
		t.Fatalf("call=%+v", call)
	}
	if call.Function.Arguments != `{"seconds":30}` {
		t.Fatalf("arguments=%q", call.Function.Arguments)
	}
}

func TestParseSSEToolStreamAssemblesMultipleIndexes(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"life_status","arguments":"{}"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"b","type":"function","function":{"name":"query_profile","arguments":"{\"name\":"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"阿测试\"}"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	}, "\n")

	resp, err := parseSSEToolStream([]byte(body))
	if err != nil {
		t.Fatalf("parseSSEToolStream error: %v", err)
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("tool_calls=%d", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Function.Name != "life_status" || resp.ToolCalls[1].Function.Name != "query_profile" {
		t.Fatalf("calls=%+v", resp.ToolCalls)
	}
	if resp.ToolCalls[1].Function.Arguments != `{"name":"阿测试"}` {
		t.Fatalf("arguments=%q", resp.ToolCalls[1].Function.Arguments)
	}
}

// finish_reason=tool_calls 但 tool_calls 为空：必须识别为协议异常，重试一次后返回错误。
func TestChatWithToolsProtocolAnomalyRetriesOnce(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[]}}]}`)
	}))
	defer srv.Close()

	provider := NewOpenAIProvider(ProviderConfig{
		BaseURL:      srv.URL,
		Model:        "test-model",
		ProviderName: "test",
		MaxRetries:   0,
		Timeout:      5,
	})
	_, err := provider.ChatWithTools([]ChatMessage{{Role: "user", Content: "hi"}}, nil)
	if !errors.Is(err, ErrToolCallsProtocol) {
		t.Fatalf("expected ErrToolCallsProtocol, got %v", err)
	}
	if hits != 2 {
		t.Fatalf("expected one retry (2 hits), got %d", hits)
	}
}

// 服务端无视 stream=false 返回 SSE 时，ChatWithTools 也要能组装出工具调用。
func TestChatWithToolsParsesSSEResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Join([]string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"life_status","arguments":""}}]},"finish_reason":null}]}`,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"x\":1}"}}]},"finish_reason":null}]}`,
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
	resp, err := provider.ChatWithTools([]ChatMessage{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool_calls=%d", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Function.Name != "life_status" || resp.ToolCalls[0].Function.Arguments != `{"x":1}` {
		t.Fatalf("call=%+v", resp.ToolCalls[0])
	}
}

func TestRecoverEmbeddedToolCallsFromContent(t *testing.T) {
	content := "<think>\n模型思考过程\n</think>\n" +
		`{"index":0,"finish_reason":"tool_calls","delta":{"role":"assistant","content":null,"tool_calls":[{"id":"call_x","index":0,"type":"function","function":{"name":"resume_work_task","arguments":"{}"}}]}}`
	tools := []ToolDefinition{{Type: "function", Function: ToolFunctionSchema{Name: "resume_work_task"}}}
	calls := recoverEmbeddedToolCalls(content, tools)
	if len(calls) != 1 {
		t.Fatalf("recovered=%d", len(calls))
	}
	if calls[0].Function.Name != "resume_work_task" || calls[0].Function.Arguments != "{}" {
		t.Fatalf("call=%+v", calls[0])
	}
}

// 本地小模型不返回结构化 tool_calls，而是在正文里写：
// {"tool_name":"list_files","params":{...}} 或 {"name":"list_files","arguments":{...}}。
func TestRecoverInlineToolNameParams(t *testing.T) {
	tools := []ToolDefinition{{Type: "function", Function: ToolFunctionSchema{Name: "list_files"}}}
	cases := []string{
		"现在就动手！\n```json\n{\"tool_name\":\"list_files\",\"params\":{\"path\":\"life/projects/x\"}}\n```",
		"{\"name\":\"list_files\",\"arguments\":{\"path\":\"life/projects/x\"}}",
	}
	for _, content := range cases {
		calls := recoverEmbeddedToolCalls(content, tools)
		if len(calls) != 1 {
			t.Fatalf("recovered=%d content=%s", len(calls), content)
		}
		if calls[0].Function.Name != "list_files" || calls[0].Function.Arguments != `{"path":"life/projects/x"}` {
			t.Fatalf("call=%+v content=%s", calls[0], content)
		}
	}
}

func TestRecoverEmbeddedToolCallsFiltersUnknownTool(t *testing.T) {
	content := `{"tool_calls":[{"id":"call_x","type":"function","function":{"name":"not_allowed","arguments":"{}"}}]}`
	tools := []ToolDefinition{{Type: "function", Function: ToolFunctionSchema{Name: "life_status"}}}
	if calls := recoverEmbeddedToolCalls(content, tools); len(calls) != 0 {
		t.Fatalf("unknown tool should be filtered, got %+v", calls)
	}
}
