package httpserve

// handler_test.go 服务端装配的契约：端点清单即路由。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/host"
)

// TestHandlerServesEndpointRegistry 路由必须来自 endpoints.Routes（这里是零依赖的观测端点）。
func TestHandlerServesEndpointRegistry(t *testing.T) {
	server := httptest.NewServer(Handler())
	defer server.Close()

	response, err := http.Get(server.URL + "/agent/kv/caches")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码 %d", response.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if _, ok := payload["entries"]; !ok {
		t.Fatalf("响应缺少缓存句柄清单: %v", payload)
	}
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("缺少跨源头: %q", got)
	}
}

// TestHandlerServesOpenAIChat /agent/chat/completions：SSE 帧、
// finish_reason 值域归一、usage 帧与 [DONE] 必须在真实 HTTP 连接上成立。
func TestHandlerServesOpenAIChat(t *testing.T) {
	host.SetDirectStream(func(_ context.Context, _ host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
		onDelta("content", "你好")
		return host.DirectResult{Content: "你好", FinishReason: "eos", PromptTokens: 5, CompletionTokens: 2}, nil
	})
	t.Cleanup(func() { host.SetDirectStream(nil) })

	server := httptest.NewServer(Handler())
	defer server.Close()

	body := `{"model":"","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`
	response, err := http.Post(server.URL+"/agent/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	text := string(raw)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码 %d: %s", response.StatusCode, text)
	}
	if ct := response.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type 不是 SSE: %s", ct)
	}
	if !strings.Contains(text, `"finish_reason":"stop"`) {
		t.Fatalf("eos 没有归一到 stop: %s", text)
	}
	if !strings.Contains(text, `"usage":{"prompt_tokens":5`) {
		t.Fatalf("include_usage 没有补 usage 帧: %s", text)
	}
	if !strings.HasSuffix(strings.TrimSpace(text), "data: [DONE]") {
		t.Fatalf("末帧不是 [DONE]: %s", text)
	}
}

// TestHandlerUnknownAgentPath /agent/* 的未知路径必须回 JSON 404，而不是静态页。
func TestHandlerUnknownAgentPath(t *testing.T) {
	server := httptest.NewServer(Handler())
	defer server.Close()

	response, err := http.Get(server.URL + "/agent/nope")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("状态码 %d", response.StatusCode)
	}
	var failure struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&failure); err != nil {
		t.Fatalf("404 不是 JSON: %v", err)
	}
	if failure.Error.Code != "unknown_url" {
		t.Fatalf("错误码不对: %+v", failure.Error)
	}
}
