package httpapi

// openai_test.go OpenAI v1 兼容面的硬约束：
//   - 首帧形态（role + 空 content + logprobs:null）；
//   - finish_reason 只出现 OpenAI 值域（eos / cancel 必须折成 stop）；
//   - 工具调用必须有 delta.tool_calls，且参数完整；
//   - 空闲截断与推理失败各有明确的终止形态（length 收尾 / error 帧后关闭）；
//   - 做不到的标准字段（n>1 / logprobs / response_format）明确 400，不静默降级。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/native"
)

// streamFrames 解析 SSE 响应：数据帧转成 JSON 对象，[DONE] 与注释帧单独标记。
type streamFrame struct {
	raw     string
	comment bool
	done    bool
	chunk   map[string]any
}

// parseFrames 按空行切分 SSE，保留注释帧与 [DONE]。
func parseFrames(t *testing.T, body string) []streamFrame {
	t.Helper()
	var out []streamFrame
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		if strings.HasPrefix(block, ":") {
			out = append(out, streamFrame{raw: block, comment: true})
			continue
		}
		if !strings.HasPrefix(block, "data: ") {
			t.Fatalf("非 SSE 帧: %q", block)
		}
		payload := strings.TrimPrefix(block, "data: ")
		if payload == "[DONE]" {
			out = append(out, streamFrame{raw: payload, done: true})
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("帧不是合法 JSON: %v（%q）", err, payload)
		}
		out = append(out, streamFrame{raw: payload, chunk: chunk})
	}
	return out
}

// TestStreamFirstFrameShape 首帧与 OpenAI 一致：role + 空 content + logprobs:null。
func TestStreamFirstFrameShape(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "答", FinishReason: "stop"}, [][2]string{{"content", "答"}})

	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}],"stream":true}`)
	frames := parseFrames(t, recorder.Body.String())
	if len(frames) < 2 {
		t.Fatalf("帧太少: %v", frames)
	}
	first := frames[0].chunk
	choices, ok := first["choices"].([]any)
	if !ok || len(choices) != 1 {
		t.Fatalf("首帧 choices 不对: %s", frames[0].raw)
	}
	choice, ok := choices[0].(map[string]any)
	if !ok {
		t.Fatalf("首帧 choice 不是对象: %s", frames[0].raw)
	}
	delta, ok := choice["delta"].(map[string]any)
	if !ok {
		t.Fatalf("首帧没有 delta: %s", frames[0].raw)
	}
	if delta["role"] != "assistant" {
		t.Fatalf("首帧 role 不对: %v", delta)
	}
	if content, exists := delta["content"]; !exists || content != "" {
		t.Fatalf("首帧必须是显式的空 content（OpenAI 形态）: %v", delta)
	}
	if choice["finish_reason"] != nil {
		t.Fatalf("首帧 finish_reason 必须是 null: %v", choice)
	}
	if _, exists := choice["logprobs"]; !exists {
		t.Fatalf("缺 logprobs 字段（OpenAI 固定形状）: %v", choice)
	}
}

// TestFinishReasonVocabulary finish_reason 只透出 OpenAI 的值域。
func TestFinishReasonVocabulary(t *testing.T) {
	cases := []struct {
		raw    string
		calls  string
		expect string
	}{
		{"stop", "", "stop"},
		{"eos", "", "stop"},
		{"cancel", "", "stop"},
		{"", "", "stop"},
		{"length", "", "length"},
		{"content_filter", "", "content_filter"},
		{"stop", `[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]`, "tool_calls"},
		{"length", `[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]`, "length"},
	}
	for _, c := range cases {
		got := finishReasonOf(host.DirectResult{FinishReason: c.raw, ToolCalls: json.RawMessage(c.calls)})
		if got != c.expect {
			t.Fatalf("stop=%q tool_calls=%v 归一成 %q，期望 %q", c.raw, c.calls != "", got, c.expect)
		}
	}

	// 非流式同样走这个函数：eos 不能原样透出。
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "答", FinishReason: "eos"}, nil)
	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	if !strings.Contains(recorder.Body.String(), `"finish_reason":"stop"`) {
		t.Fatalf("eos 没有折成 stop: %s", recorder.Body.String())
	}
}

// TestStreamToolCallsDeltas 工具调用在流里必须给出完整参数，finish_reason=tool_calls。
func TestStreamToolCallsDeltas(t *testing.T) {
	resetKV(t)
	calls := `[{"id":"call_abc","type":"function","function":{"name":"search","arguments":"{\"q\":\"x\"}"}}]`
	stubEngine(t, host.DirectResult{ToolCalls: json.RawMessage(calls), FinishReason: "stop"}, nil)

	recorder := postChat(t, `{"messages":[{"role":"user","content":"hi"}],"stream":true}`)
	frames := parseFrames(t, recorder.Body.String())

	var sawCall bool
	var finish string
	for _, frame := range frames {
		if frame.done || frame.comment {
			continue
		}
		choices, _ := frame.chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		choice := choices[0].(map[string]any)
		if reason, ok := choice["finish_reason"].(string); ok {
			finish = reason
		}
		delta, _ := choice["delta"].(map[string]any)
		toolCalls, ok := delta["tool_calls"].([]any)
		if !ok || len(toolCalls) == 0 {
			continue
		}
		call := toolCalls[0].(map[string]any)
		if call["id"] != "call_abc" || call["type"] != "function" {
			t.Fatalf("tool_calls 帧缺 id/type: %v", call)
		}
		function := call["function"].(map[string]any)
		if function["name"] != "search" || function["arguments"] != `{"q":"x"}` {
			t.Fatalf("tool_calls 参数不完整: %v", function)
		}
		sawCall = true
	}
	if !sawCall {
		t.Fatalf("流里没有 delta.tool_calls: %s", recorder.Body.String())
	}
	if finish != "tool_calls" {
		t.Fatalf("finish_reason 不是 tool_calls: %q", finish)
	}
	if !frames[len(frames)-1].done {
		t.Fatalf("末帧不是 [DONE]: %v", frames[len(frames)-1].raw)
	}
}

// TestStreamIdleTruncation 空闲上限触发时按 length 收尾，而不是无声断流。
func TestStreamIdleTruncation(t *testing.T) {
	resetKV(t)
	previous := streamIdleTimeout
	streamIdleTimeout = 40 * time.Millisecond
	t.Cleanup(func() { streamIdleTimeout = previous })

	host.SetDirectStream(func(ctx context.Context, _ host.DirectRequest, _ host.DirectDeltaFunc) (host.DirectResult, error) {
		<-ctx.Done()
		return host.DirectResult{}, ctx.Err()
	})
	t.Cleanup(func() { host.SetDirectStream(nil) })

	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	recorder := httptest.NewRecorder()
	ChatHandler(recorder, request)

	frames := parseFrames(t, recorder.Body.String())
	if len(frames) < 2 {
		t.Fatalf("空闲截断后没有任何收尾帧: %q", recorder.Body.String())
	}
	last := frames[len(frames)-1]
	if !last.done {
		t.Fatalf("末帧不是 [DONE]: %q", last.raw)
	}
	var finish string
	for _, frame := range frames {
		choices, _ := frame.chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		if reason, ok := choices[0].(map[string]any)["finish_reason"].(string); ok {
			finish = reason
		}
	}
	if finish != "length" {
		t.Fatalf("空闲截断的 finish_reason 应为 length，实际 %q（%s）", finish, recorder.Body.String())
	}
}

// TestStreamEngineError OpenAI 形态的错误帧：error 对象后关闭，不发 finish 帧、不发 [DONE]。
func TestStreamEngineError(t *testing.T) {
	resetKV(t)
	host.SetDirectStream(func(context.Context, host.DirectRequest, host.DirectDeltaFunc) (host.DirectResult, error) {
		return host.DirectResult{}, errors.New("引擎崩了")
	})
	t.Cleanup(func() { host.SetDirectStream(nil) })

	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	recorder := httptest.NewRecorder()
	ChatHandler(recorder, request)

	frames := parseFrames(t, recorder.Body.String())
	if len(frames) == 0 {
		t.Fatalf("没有任何帧: %q", recorder.Body.String())
	}
	last := frames[len(frames)-1]
	if last.done {
		t.Fatalf("推理失败不应补 [DONE]: %q", recorder.Body.String())
	}
	failure, ok := last.chunk["error"].(map[string]any)
	if !ok {
		t.Fatalf("末帧不是 error 对象: %q", last.raw)
	}
	if failure["type"] != "server_error" || !strings.Contains(failure["message"].(string), "引擎崩了") {
		t.Fatalf("error 对象字段不对: %v", failure)
	}
	for _, frame := range frames {
		choices, _ := frame.chunk["choices"].([]any)
		for _, choice := range choices {
			if _, ok := choice.(map[string]any)["finish_reason"].(string); ok {
				t.Fatalf("推理失败不应再发 finish 帧: %q", frame.raw)
			}
		}
	}
}

// TestStreamHeartbeatKeepsConnectionAlive 首 token 之前必须有注释帧，且不能出现在 [DONE] 之后。
func TestStreamHeartbeatKeepsConnectionAlive(t *testing.T) {
	resetKV(t)
	previous := streamHeartbeatInterval
	streamHeartbeatInterval = 10 * time.Millisecond
	t.Cleanup(func() { streamHeartbeatInterval = previous })

	host.SetDirectStream(func(context.Context, host.DirectRequest, host.DirectDeltaFunc) (host.DirectResult, error) {
		time.Sleep(60 * time.Millisecond) // 模拟冷 prefill
		return host.DirectResult{Content: "答", FinishReason: "stop"}, nil
	})
	t.Cleanup(func() { host.SetDirectStream(nil) })

	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`))
	recorder := httptest.NewRecorder()
	ChatHandler(recorder, request)

	frames := parseFrames(t, recorder.Body.String())
	var lastHeartbeat, doneAt int
	for i, frame := range frames {
		if frame.comment {
			lastHeartbeat = i
		}
		if frame.done {
			doneAt = i
		}
	}
	if lastHeartbeat == 0 {
		t.Fatalf("等待期间没有保活帧: %q", recorder.Body.String())
	}
	if doneAt < lastHeartbeat {
		t.Fatalf("保活帧出现在 [DONE] 之后: %q", recorder.Body.String())
	}
}

// TestUnsupportedParamsStdFields 做不到的标准字段明确 400，并指出 param。
func TestUnsupportedParamsStdFields(t *testing.T) {
	resetKV(t)
	stubEngine(t, host.DirectResult{Content: "ok"}, nil)

	cases := []struct {
		body  string
		param string
	}{
		{`{"messages":[{"role":"user","content":"hi"}],"n":2}`, "n"},
		{`{"messages":[{"role":"user","content":"hi"}],"n":0}`, "n"},
		{`{"messages":[{"role":"user","content":"hi"}],"logprobs":true}`, "logprobs"},
		{`{"messages":[{"role":"user","content":"hi"}],"top_logprobs":3}`, "top_logprobs"},
		{`{"messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`, "response_format"},
	}
	for _, c := range cases {
		recorder := postChat(t, c.body)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 应回 400，实际 %d: %s", c.param, recorder.Code, recorder.Body.String())
		}
		var failure struct {
			Error chatError `json:"error"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
			t.Fatalf("错误体不是 JSON: %v", err)
		}
		if failure.Error.Param != c.param || failure.Error.Type != "invalid_request_error" {
			t.Fatalf("错误体 param/type 不对: %s", recorder.Body.String())
		}
	}

	// 支持的取值仍然放行：n=1、text、logprobs 未开启。
	for _, body := range []string{
		`{"messages":[{"role":"user","content":"hi"}],"n":1}`,
		`{"messages":[{"role":"user","content":"hi"}],"response_format":{"type":"text"}}`,
		`{"messages":[{"role":"user","content":"hi"}],"logprobs":false}`,
	} {
		if recorder := postChat(t, body); recorder.Code != http.StatusOK {
			t.Fatalf("%s 应放行，实际 %d: %s", body, recorder.Code, recorder.Body.String())
		}
	}
}

// TestMaxCompletionTokensAlias 新版字段名补一份 max_tokens 给引擎。
func TestMaxCompletionTokensAlias(t *testing.T) {
	resetKV(t)
	captured := stubEngine(t, host.DirectResult{Content: "ok"}, nil)
	postChat(t, `{"messages":[{"role":"user","content":"hi"}],"max_completion_tokens":128}`)
	if got := string(captured.Params["max_tokens"]); got != "128" {
		t.Fatalf("max_completion_tokens 没有补成 max_tokens: %q", got)
	}

	postChat(t, `{"messages":[{"role":"user","content":"hi"}],"max_tokens":64,"max_completion_tokens":128}`)
	if got := string(captured.Params["max_tokens"]); got != "64" {
		t.Fatalf("两个都给时应以 max_tokens 为准: %q", got)
	}
}

// TestMethodNotAllowedIsJSON 405 也必须是 OpenAI 的错误体（SDK 会解析它）。
func TestMethodNotAllowedIsJSON(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/agent/chat/completions", nil)
	recorder := httptest.NewRecorder()
	ChatHandler(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 %d", recorder.Code)
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type 不是 JSON: %s", ct)
	}
	var failure struct {
		Error chatError `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
		t.Fatalf("错误体不是 JSON: %v", err)
	}
	if failure.Error.Message == "" {
		t.Fatalf("错误体缺 message: %s", recorder.Body.String())
	}
}

// TestModelRetrieveShape /agent/models/{id}：已知 id 回 model 对象，未知 id 回 model_not_found。
func TestModelRetrieveShape(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/agent/models/primary_reasoning", nil)
	recorder := httptest.NewRecorder()
	ModelRetrieveHandler(recorder, request)
	// 测试环境没有装载模型配置：未知 id 必须是 404 + model_not_found。
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("未装载配置时应 404，实际 %d: %s", recorder.Code, recorder.Body.String())
	}
	var failure struct {
		Error chatError `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &failure); err != nil {
		t.Fatalf("错误体不是 JSON: %v", err)
	}
	if failure.Error.Code != "model_not_found" {
		t.Fatalf("错误码不是 model_not_found: %s", recorder.Body.String())
	}

	// 尾部斜杠退化成清单，而不是 404。
	request = httptest.NewRequest(http.MethodGet, "/agent/models/", nil)
	recorder = httptest.NewRecorder()
	ModelRetrieveHandler(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"object":"list"`) {
		t.Fatalf("/agent/models/ 应回清单，实际 %d: %s", recorder.Code, recorder.Body.String())
	}
}

// TestClassifyEngineFailure 只有「请求写错了」的原生失败才回 400。
//
// 回归点：上下文超限与「模型没有视觉投影」曾经一律回 502，SDK 把 5xx 当服务端
// 故障反复重试同一个必然失败的请求——这正是外部客户端「无报错地一直重试」的成因。
func TestClassifyEngineFailure(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantNil   bool
		wantCode  string
		wantParam string
	}{
		{"上下文超限", &native.NativeError{Code: native.ErrArg, Message: "ht_chat: prompt 超过上下文长度"},
			false, "context_length_exceeded", "messages"},
		{"上下文已满", &native.NativeError{Code: native.ErrArg, Message: "ht_chat: 上下文已满，没有生成余量（prompt 44022 tok，上限 32768 tok）"},
			false, "context_length_exceeded", "messages"},
		{"参数错误", &native.NativeError{Code: native.ErrArg, Message: "ht_chat: 缺少 messages"},
			false, "invalid_value", "messages"},
		{"不支持的能力", &native.NativeError{Code: native.ErrUnsupported, Message: "ht_chat: 模型未装载视觉投影（mmproj），无法处理图片"},
			false, "unsupported_input", "messages"},
		{"后端错误仍是服务端故障", &native.NativeError{Code: native.ErrBackend, Message: "显存不足"}, true, "", ""},
		{"忙仍是服务端故障", &native.NativeError{Code: native.ErrBusy, Message: "句柄正在执行其它请求"}, true, "", ""},
		{"非原生错误", errors.New("some other failure"), true, "", ""},
	}
	for _, c := range cases {
		got := classifyEngineFailure(c.err, "messages")
		if c.wantNil {
			if got != nil {
				t.Fatalf("%s：不应判成客户端错误，得到 %+v", c.name, got)
			}
			continue
		}
		if got == nil {
			t.Fatalf("%s：应判成客户端错误", c.name)
		}
		if got.Status != http.StatusBadRequest || got.Code != c.wantCode || got.Param != c.wantParam {
			t.Fatalf("%s：得到 %d/%s/%s，want 400/%s/%s",
				c.name, got.Status, got.Code, got.Param, c.wantCode, c.wantParam)
		}
	}
}

// TestValidateMessageRoles 未知角色必须 400：模板会把整条消息丢掉，静默丢内容更糟。
func TestValidateMessageRoles(t *testing.T) {
	ok := json.RawMessage(`[{"role":"system","content":"s"},{"role":"user","content":"u"},
		{"role":"assistant","content":"a"},{"role":"tool","content":"t","tool_call_id":"1"}]`)
	if failure := validateMessageRoles(ok); failure != nil {
		t.Fatalf("标准角色被判非法: %+v", failure)
	}
	bad := json.RawMessage(`[{"role":"user","content":"u"},{"role":"wizard","content":"w"}]`)
	failure := validateMessageRoles(bad)
	if failure == nil || failure.Param != "messages[1].role" {
		t.Fatalf("未知角色应报 messages[1].role，得到 %+v", failure)
	}
	missing := validateMessageRoles(json.RawMessage(`[{"content":"no role"}]`))
	if missing == nil || missing.Param != "messages[0].role" {
		t.Fatalf("缺 role 应报 messages[0].role，得到 %+v", missing)
	}
	if notArray := validateMessageRoles(json.RawMessage(`"just a string"`)); notArray == nil {
		t.Fatal("非数组 messages 应被拒")
	}
}

// TestStreamErrorFrameCarriesRequestFault 流内错误帧同样要区分「请求错」与「服务端错」。
func TestStreamErrorFrameCarriesRequestFault(t *testing.T) {
	rec := httptest.NewRecorder()
	sink := newSSESink(rec)
	writeStreamError(sink, &native.NativeError{Code: native.ErrArg, Message: "ht_chat: prompt 超过上下文长度"})
	body := rec.Body.String()
	if !strings.Contains(body, `"type":"invalid_request_error"`) ||
		!strings.Contains(body, `"code":"context_length_exceeded"`) {
		t.Fatalf("流内错误帧未标注请求错误形态: %s", body)
	}
	if strings.Contains(body, "[DONE]") {
		t.Fatalf("错误帧之后不应发 [DONE]: %s", body)
	}
}
