package httpapi

// api_test.go /agent/chat/completions 的对外契约：
// 流式 SSE、DeepSeek 风格思考默认开启、KV 缓存凭据两种模式、网络请求的实况条目，
// 以及老调用方（不带任何新字段）仍然拿到原来的非流式响应。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
)

// errWriteFailed 模拟客户端断开后的写失败。
var errWriteFailed = errors.New("connection reset")

// capturedRequest 假引擎收到的一次请求。
type capturedRequest struct {
	Model    string
	Messages json.RawMessage
	Params   map[string]json.RawMessage
}

// stubEngine 用假引擎替换直驱实现，返回最近一次请求的捕获点。
func stubEngine(t *testing.T, result host.DirectResult, deltas [][2]string) *capturedRequest {
	t.Helper()
	captured := &capturedRequest{}
	host.SetDirectChat(func(_ context.Context, req host.DirectRequest) (host.DirectResult, error) {
		captured.Model, captured.Messages, captured.Params = req.Model, req.Messages, req.Params
		return result, nil
	})
	host.SetDirectStream(func(_ context.Context, req host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
		captured.Model, captured.Messages, captured.Params = req.Model, req.Messages, req.Params
		for _, delta := range deltas {
			if !onDelta(delta[0], delta[1]) {
				break
			}
		}
		return result, nil
	})
	t.Cleanup(func() {
		host.SetDirectChat(nil)
		host.SetDirectStream(nil)
	})
	return captured
}

// postChat 发一次 /agent/chat/completions 请求。
func postChat(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	ChatHandler(recorder, request)
	return recorder
}

// resetKV 清空凭据表与信封钩子（用例之间隔离）。
func resetKV(t *testing.T) {
	t.Helper()
	kvCaches.Reset()
	PrepareMessagesFunc = nil
	t.Cleanup(func() {
		kvCaches.Reset()
		PrepareMessagesFunc = nil
	})
}

// sseEvents 解析 SSE 响应体，返回每帧的 data 内容（保活注释帧跳过）。
func sseEvents(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" || strings.HasPrefix(block, ":") {
			continue
		}
		if !strings.HasPrefix(block, "data: ") {
			t.Fatalf("非 SSE 帧: %q", block)
		}
		out = append(out, strings.TrimPrefix(block, "data: "))
	}
	return out
}

// TestNonStreamKeepsLegacyShape 老调用方不带新字段：仍是 chat.completion + choices。
func TestNonStreamKeepsLegacyShape(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "你好", FinishReason: "stop"}, nil)

	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	var resp struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		KVCache *kvCacheOutput `json:"kv_cache"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if resp.Object != "chat.completion" || len(resp.Choices) != 1 {
		t.Fatalf("响应结构变了: %s", recorder.Body.String())
	}
	if resp.Choices[0].Message.Content != "你好" || resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("正文或结束原因丢失: %s", recorder.Body.String())
	}
	if resp.KVCache != nil {
		t.Fatal("未开启缓存时不应返回 kv_cache")
	}
}

// TestNonStreamReturnsReasoningByDefault 思考默认输出（DeepSeek 风格 reasoning_content）。
func TestNonStreamReturnsReasoningByDefault(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "答", Reasoning: "想一想", FinishReason: "stop"}, nil)

	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	var resp struct {
		Choices []struct {
			Message struct {
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if resp.Choices[0].Message.Reasoning != "想一想" {
		t.Fatalf("思考没有随响应返回: %s", recorder.Body.String())
	}
}

// TestThinkingEnabledByDefaultAndOverridable thinking 缺省为 true，显式 false 要透传。
func TestThinkingEnabledByDefaultAndOverridable(t *testing.T) {
	resetKV(t)
	captured := stubEngine(t, host.DirectResult{Content: "ok"}, nil)
	postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if got := string(captured.Params["thinking"]); got != "true" {
		t.Fatalf("thinking 默认值不是 true: %s", got)
	}
	postChat(t, `{"messages":[{"role":"user","content":"hi"}],"thinking":false}`)
	if got := string(captured.Params["thinking"]); got != "false" {
		t.Fatalf("thinking 显式关闭被改写: %s", got)
	}
}

// TestStreamEmitsSSE 流式输出：role → reasoning_content → content → finish_reason → [DONE]。
//
// usage 帧按 OpenAI 标准只在 stream_options.include_usage 时出现，因此这里显式带上它。
func TestStreamEmitsSSE(t *testing.T) {
	resetKV(t)
	stubEngine(t,
		host.DirectResult{Content: "答", Reasoning: "想", PromptTokens: 9, CompletionTokens: 2, FinishReason: "stop"},
		[][2]string{{"think", "想"}, {"content", "答"}},
	)

	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}],"stream":true,`+
		`"stream_options":{"include_usage":true}}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type 不是 SSE: %s", ct)
	}
	events := sseEvents(t, recorder.Body.String())
	if len(events) < 4 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("SSE 帧不完整: %v", events)
	}
	var sawReasoning, sawContent, sawFinish, sawUsage bool
	for _, event := range events {
		if event == "[DONE]" {
			continue
		}
		var chunk struct {
			Object  string `json:"object"`
			Choices []struct {
				Delta struct {
					Role      string `json:"role"`
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *chatUsage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(event), &chunk); err != nil {
			t.Fatalf("帧不是合法 JSON: %v（%q）", err, event)
		}
		if chunk.Object != "chat.completion.chunk" {
			t.Fatalf("流式帧 object 不对: %q", event)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Reasoning == "想" {
				sawReasoning = true
			}
			if choice.Delta.Content == "答" {
				sawContent = true
			}
			if choice.FinishReason != nil && *choice.FinishReason == "stop" {
				sawFinish = true
			}
		}
		if chunk.Usage != nil && chunk.Usage.PromptTokens == 9 {
			sawUsage = true
		}
	}
	if !sawReasoning || !sawContent || !sawFinish || !sawUsage {
		t.Fatalf("SSE 缺少必要帧: reasoning=%v content=%v finish=%v usage=%v（%v）",
			sawReasoning, sawContent, sawFinish, sawUsage, events)
	}
}

func TestChatAudioPrepareHookBeforeDirectChat(t *testing.T) {
	resetKV(t)
	captured := stubEngine(t, host.DirectResult{Content: "收到", FinishReason: "stop"}, nil)
	var preparedCalls int
	PrepareMessagesFunc = func(messages json.RawMessage) (json.RawMessage, error) {
		preparedCalls++
		if !strings.Contains(string(messages), `"input_audio"`) {
			t.Fatalf("audio part missing before prepare: %s", messages)
		}
		return messages, nil
	}

	body := `{"messages":[{"role":"user","content":[{"type":"text","text":"听这段"},` +
		`{"type":"input_audio","input_audio":{"data":"AQID","format":"wav"}}]}]}`
	recorder := postChat(t, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	if preparedCalls != 1 {
		t.Fatalf("prepare calls = %d, want 1", preparedCalls)
	}
	if !strings.Contains(string(captured.Messages), `"input_audio"`) ||
		!strings.Contains(string(captured.Messages), `"data":"AQID"`) {
		t.Fatalf("audio did not reach DirectChat unchanged: %s", captured.Messages)
	}
	if strings.Contains(string(captured.Messages), "audio_handle") {
		t.Fatalf("audio was converted to resource/ASR handle: %s", captured.Messages)
	}
}

func TestChatAudioPrepareErrorDoesNotCallEngine(t *testing.T) {
	resetKV(t)
	called := false
	host.SetDirectChat(func(context.Context, host.DirectRequest) (host.DirectResult, error) {
		called = true
		return host.DirectResult{}, nil
	})
	t.Cleanup(func() { host.SetDirectChat(nil) })
	PrepareMessagesFunc = func(json.RawMessage) (json.RawMessage, error) {
		return nil, errors.New("音频 base64 非法")
	}

	recorder := postChat(t, `{"messages":[{"role":"user","content":[]}]}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
	if called {
		t.Fatal("DirectChat called after message preparation failed")
	}
	if !strings.Contains(recorder.Body.String(), "音频 base64 非法") {
		t.Fatalf("error body does not preserve reason: %s", recorder.Body.String())
	}
}

// stubModels 用固定表替换模型名解析（用例不装载真实引擎配置）。
func stubModels(t *testing.T, table map[string]hconfig.Model) {
	t.Helper()
	previous := modelKeyFn
	modelKeyFn = func(name string) (hconfig.Model, bool) {
		m, ok := table[name]
		return m, ok
	}
	t.Cleanup(func() { modelKeyFn = previous })
}

// TestChatModelRouting 请求里的 model 决定直驱到哪个模型；不填走主推理模型。
func TestChatModelRouting(t *testing.T) {
	resetKV(t)
	stubModels(t, map[string]hconfig.Model{
		"primary_reasoning": {ID: "primary_reasoning", Kind: "vlm"},
		"qwen-3.6":          {ID: "qwen-3.6", Kind: "vlm"},
		"text_embedding":    {ID: "text_embedding", Kind: "embedding"},
	})

	captured := stubEngine(t, host.DirectResult{Content: "ok"}, nil)
	postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if captured.Model != "primary_reasoning" {
		t.Fatalf("缺省模型不是主推理模型: %q", captured.Model)
	}
	if _, ok := captured.Params["model"]; ok {
		t.Fatal("model 不应下发给引擎（已解析成直驱模型）")
	}

	postChat(t, `{"messages":[{"role":"user","content":"hi"}],"model":"qwen-3.6"}`)
	if captured.Model != "qwen-3.6" {
		t.Fatalf("指定模型没有被采用: %q", captured.Model)
	}

	// 未知模型：OpenAI 形状的 404，param 指向 model。
	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}],"model":"nope"}`)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("未知模型应返回 404，实际 %d: %s", recorder.Code, recorder.Body.String())
	}
	var failure struct {
		Error chatError `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
		t.Fatalf("错误体不是合法 JSON: %v", err)
	}
	if failure.Error.Type != "invalid_request_error" || failure.Error.Param != "model" {
		t.Fatalf("错误体缺少 type/param: %s", recorder.Body.String())
	}

	// 非对话类模型：同样在协议层拒掉。
	recorder = postChat(t, `{"messages":[{"role":"user","content":"hi"}],"model":"text_embedding"}`)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("嵌入模型不应接受对话补全，实际 %d", recorder.Code)
	}
}

// TestEmbeddingInputs 嵌入的 input 支持字符串与字符串数组（OpenAI 标准形态）。
func TestEmbeddingInputs(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{`"一段文本"`, 1, true},
		{`["a","b","c"]`, 3, true},
		{`"   "`, 0, false},
		{`[]`, 0, false},
		{`["a",""]`, 0, false},
		{`null`, 0, false},
	}
	for _, c := range cases {
		inputs, ok := embeddingInputs(json.RawMessage(c.raw))
		if ok != c.ok || len(inputs) != c.want {
			t.Fatalf("input=%s 解析成 %v（ok=%v），期望 %d 条（ok=%v）", c.raw, inputs, ok, c.want, c.ok)
		}
	}
}

// TestModelsListShape 模型清单是 OpenAI 的 list 形状，扩展字段并行给出。
func TestModelsListShape(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/agent/models", nil)
	recorder := httptest.NewRecorder()
	ModelsHandler(recorder, request)

	var body struct {
		Object string           `json:"object"`
		Data   []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if body.Object != "list" {
		t.Fatalf("object 不是 list: %s", recorder.Body.String())
	}
	if body.Data == nil {
		t.Fatal("data 必须是数组（无模型时为空数组）")
	}
}

// TestStreamCancelStopsGeneration 客户端断开后不再继续生成。
func TestStreamCancelStopsGeneration(t *testing.T) {
	resetKV(t)
	stopped := false
	host.SetDirectStream(func(_ context.Context, _ host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
		onDelta("content", "a")
		if !onDelta("content", "b") {
			stopped = true
		}
		return host.DirectResult{Content: "ab"}, nil
	})
	t.Cleanup(func() { host.SetDirectStream(nil) })

	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	recorder := &failingWriter{header: http.Header{}}
	ChatHandler(recorder, request)
	if !stopped {
		t.Fatalf("写失败后必须让引擎停止生成（writes=%d headers=%v）", recorder.writes, recorder.header)
	}
}

// failingWriter 第一次写就失败，模拟客户端断开。
type failingWriter struct {
	header http.Header
	wrote  bool
	writes int
}

func (w *failingWriter) Header() http.Header { return w.header }
func (w *failingWriter) WriteHeader(int)     {}
func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if !w.wrote {
		w.wrote = true
		return len(p), nil // 首帧（role）成功
	}
	return 0, errWriteFailed
}

// TestNetworkRoleLiveEntry HTTP 请求在实况里登记为「网络请求」，并推送增量。
func TestNetworkRoleLiveEntry(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "答", Reasoning: "想"}, nil)
	sink := &recordingSink{}
	host.SetLiveSink(sink)
	t.Cleanup(func() { host.SetLiveSink(nil) })

	postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if sink.role != host.RoleNetwork {
		t.Fatalf("实况角色不是网络请求: %q", sink.role)
	}
	if !sink.began || !sink.ended {
		t.Fatalf("实况轮次没有开始/结束: begin=%v end=%v", sink.began, sink.ended)
	}
	if sink.lastModel != "primary_reasoning" {
		t.Fatalf("实况没有上报模型: %q", sink.lastModel)
	}
	if !strings.Contains(sink.think.String(), "想") || !strings.Contains(sink.content.String(), "答") {
		t.Fatalf("实况没有收到内容: think=%q content=%q", sink.think.String(), sink.content.String())
	}
}

// recordingSink 记录实况事件。
type recordingSink struct {
	mu        sync.Mutex
	role      string
	lastModel string
	began     bool
	ended     bool
	think     strings.Builder
	content   strings.Builder
}

func (s *recordingSink) Begin(role string)        { s.mu.Lock(); s.role = role; s.began = true; s.mu.Unlock() }
func (s *recordingSink) Model(role, model string) { s.mu.Lock(); s.lastModel = model; s.mu.Unlock() }
func (s *recordingSink) Delta(role, kind, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == "think" {
		s.think.WriteString(text)
		return
	}
	s.content.WriteString(text)
}
func (s *recordingSink) End(role string) { s.mu.Lock(); s.ended = true; s.mu.Unlock() }
