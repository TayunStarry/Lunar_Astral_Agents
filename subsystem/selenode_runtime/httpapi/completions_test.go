package httpapi

// completions_test.go /agent/completions 兼容层的契约：
//   - prompt 映射成一条 user 消息，思考缺省关闭；
//   - 非流式 object 是 text_completion，正文在 choices[].text；
//   - 流式帧形态是 choices[].text，终止语义（finish → 可选 usage → [DONE]）与 chat 一致；
//   - echo / suffix / best_of>1 / prompt 数组 / thinking:true 明确 400，不静默降级。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/host"
)

// postCompletion 发一次 /agent/completions 请求。
func postCompletion(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/agent/completions", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	CompletionsHandler(recorder, request)
	return recorder
}

// TestCompletionMapsPromptToUserMessage prompt 走聊天模板：消息数组只有一条 user。
func TestCompletionMapsPromptToUserMessage(t *testing.T) {
	resetKV(t)
	captured := stubEngine(t, host.DirectResult{Content: "诗", FinishReason: "stop"}, nil)

	recorder := postCompletion(t, `{"prompt":"写一句关于海的诗","max_tokens":32}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	var messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(captured.Messages, &messages); err != nil {
		t.Fatalf("messages 不是数组: %v（%s）", err, string(captured.Messages))
	}
	if len(messages) != 1 || messages[0].Role != "user" || messages[0].Content != "写一句关于海的诗" {
		t.Fatalf("prompt 没有映射成单条 user 消息: %+v", messages)
	}
	if got := string(captured.Params["thinking"]); got != "false" {
		t.Fatalf("文本补全的 thinking 必须缺省关闭: %q", got)
	}
	for _, key := range []string{"prompt", "stream"} {
		if _, exists := captured.Params[key]; exists {
			t.Fatalf("%s 不应下发给引擎", key)
		}
	}
	if got := string(captured.Params["max_tokens"]); got != "32" {
		t.Fatalf("max_tokens 没有透传: %q", got)
	}
}

// TestCompletionNonStreamShape 非流式：object=text_completion，正文在 choices[].text。
func TestCompletionNonStreamShape(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "海浪在头顶翻涌", FinishReason: "eos", PromptTokens: 7, CompletionTokens: 5}, nil)

	recorder := postCompletion(t, `{"prompt":"写一句关于海的话"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Object  string `json:"object"`
		Choices []struct {
			Text         string `json:"text"`
			Index        int    `json:"index"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *chatUsage `json:"usage"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if response.Object != "text_completion" {
		t.Fatalf("object 不是 text_completion: %s", recorder.Body.String())
	}
	if len(response.Choices) != 1 || response.Choices[0].Text != "海浪在头顶翻涌" {
		t.Fatalf("正文没有落在 choices[].text: %s", recorder.Body.String())
	}
	if response.Choices[0].FinishReason != "stop" {
		t.Fatalf("eos 没有归一到 stop: %s", recorder.Body.String())
	}
	if response.Usage == nil || response.Usage.PromptTokens != 7 {
		t.Fatalf("usage 缺失: %s", recorder.Body.String())
	}
}

// TestCompletionStreamShape 流式：空 text 首帧 → 增量 → finish → usage → [DONE]。
func TestCompletionStreamShape(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "甲乙", FinishReason: "stop", PromptTokens: 3, CompletionTokens: 2},
		[][2]string{{"content", "甲"}, {"content", "乙"}},
	)

	recorder := postCompletion(t, `{"prompt":"写两个字","stream":true,"stream_options":{"include_usage":true}}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", recorder.Code, recorder.Body.String())
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type 不是 SSE: %s", ct)
	}
	frames := parseFrames(t, recorder.Body.String())
	if len(frames) < 5 {
		t.Fatalf("帧太少: %v", frames)
	}
	if !frames[len(frames)-1].done {
		t.Fatalf("末帧不是 [DONE]: %q", frames[len(frames)-1].raw)
	}

	var texts strings.Builder
	var finish string
	var usageSeen bool
	for _, frame := range frames {
		if frame.done || frame.comment {
			continue
		}
		if frame.chunk["object"] != "text_completion" {
			t.Fatalf("流式帧 object 不是 text_completion: %q", frame.raw)
		}
		choices, _ := frame.chunk["choices"].([]any)
		if len(choices) == 0 {
			if frame.chunk["usage"] != nil {
				usageSeen = true
			}
			continue
		}
		choice := choices[0].(map[string]any)
		if text, ok := choice["text"].(string); ok {
			texts.WriteString(text)
		}
		if reason, ok := choice["finish_reason"].(string); ok {
			finish = reason
		}
	}
	if texts.String() != "甲乙" {
		t.Fatalf("拼回来的正文不对: %q", texts.String())
	}
	if finish != "stop" {
		t.Fatalf("finish_reason 不对: %q", finish)
	}
	if !usageSeen {
		t.Fatalf("include_usage 没有补 usage 帧: %s", recorder.Body.String())
	}
}

// TestCompletionRejectsUnsupported 做不到的字段明确 400 并指出 param。
func TestCompletionRejectsUnsupported(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "ok"}, nil)

	cases := []struct {
		body  string
		param string
	}{
		{`{"prompt":["a","b"]}`, "prompt"},
		{`{"prompt":[1,2,3]}`, "prompt"},
		{`{"prompt":"a","echo":true}`, "echo"},
		{`{"prompt":"a","suffix":"结尾"}`, "suffix"},
		{`{"prompt":"a","best_of":2}`, "best_of"},
		{`{"prompt":"a","thinking":true}`, "thinking"},
		{`{"prompt":"a","logprobs":2}`, "logprobs"},
		{`{"prompt":"a","n":2}`, "n"},
	}
	for _, c := range cases {
		recorder := postCompletion(t, c.body)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 应回 400，实际 %d: %s", c.param, recorder.Code, recorder.Body.String())
		}
		var failure struct {
			Error chatError `json:"error"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
			t.Fatalf("错误体不是 JSON: %v", err)
		}
		if failure.Error.Param != c.param {
			t.Fatalf("错误 param 应为 %q，实际 %q（%s）", c.param, failure.Error.Param, recorder.Body.String())
		}
	}

	// 支持的单条写法仍然放行。
	for _, body := range []string{
		`{"prompt":"a"}`,
		`{"prompt":"a","thinking":false}`,
		`{"prompt":"a","best_of":1,"echo":false}`,
	} {
		if recorder := postCompletion(t, body); recorder.Code != http.StatusOK {
			t.Fatalf("%s 应放行，实际 %d: %s", body, recorder.Code, recorder.Body.String())
		}
	}
}
