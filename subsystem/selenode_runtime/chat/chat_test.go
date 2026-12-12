package chat

// chat_test.go 直驱推理的单元契约：协议字段过滤、思考分流、取消传播与结果解析。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/host"
)

// stubChat 用可编程的假引擎替换原生调用，返回恢复函数。
func stubChat(t *testing.T, fn func(model, body string, cb func(kind, text string) bool) (string, error)) {
	t.Helper()
	previous := chatFn
	chatFn = fn
	t.Cleanup(func() { chatFn = previous })
}

// directRequest 构造一条最小直驱请求。
func directRequest(t *testing.T, params map[string]string) host.DirectRequest {
	t.Helper()
	raw := make(map[string]json.RawMessage, len(params))
	for key, value := range params {
		raw[key] = json.RawMessage(value)
	}
	return host.DirectRequest{
		Messages: json.RawMessage(`[{"role":"user","content":"你好"}]`),
		Params:   raw,
	}
}

// TestStreamForwardsThinkAndContent 思考与正文必须分通道到达调用方。
func TestStreamForwardsThinkAndContent(t *testing.T) {
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		cb("think", "先看一下")
		cb("content", "好了")
		return `{"text":"好了","reasoning":"先看一下","tokens":2,"prompt_tokens":11,"cached_tokens":7,"stop":"stop"}`, nil
	})

	var deltas []string
	result, err := Stream(context.Background(), directRequest(t, nil), func(kind, text string) bool {
		deltas = append(deltas, kind+":"+text)
		return true
	})
	if err != nil {
		t.Fatalf("推理失败: %v", err)
	}
	want := []string{"think:先看一下", "content:好了"}
	if strings.Join(deltas, "|") != strings.Join(want, "|") {
		t.Fatalf("增量顺序不对: %v", deltas)
	}
	if result.Reasoning != "先看一下" || result.Content != "好了" {
		t.Fatalf("结果字段不对: %+v", result)
	}
	if result.PromptTokens != 11 || result.CompletionTokens != 2 || result.CachedTokens != 7 {
		t.Fatalf("用量字段没有带出: %+v", result)
	}
}

// TestProtocolKeysNotForwarded 协议字段不能下发引擎，其余参数原样保留。
func TestProtocolKeysNotForwarded(t *testing.T) {
	var received map[string]any
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		if err := json.Unmarshal([]byte(body), &received); err != nil {
			t.Fatalf("请求体不是合法 JSON: %v", err)
		}
		return `{"text":"ok","tokens":1,"prompt_tokens":3,"stop":"stop"}`, nil
	})

	_, err := Direct(context.Background(), directRequest(t, map[string]string{
		"stream":           "true",
		"stream_options":   `{"include_usage":true}`,
		"include_kv_cache": "true",
		"kv_cache":         `{"mode":"full"}`,
		"model":            `"gpt-4o"`,
		"temperature":      "0.3",
	}))
	if err != nil {
		t.Fatalf("推理失败: %v", err)
	}
	for _, key := range []string{"stream", "stream_options", "include_kv_cache", "kv_cache", "model"} {
		if _, ok := received[key]; ok {
			t.Fatalf("协议字段 %s 不应下发引擎: %v", key, received)
		}
	}
	if received["temperature"] != 0.3 {
		t.Fatalf("采样参数被丢弃: %v", received)
	}
}

// TestCancelPropagates 调用方取消后必须让引擎收到停止信号。
func TestCancelPropagates(t *testing.T) {
	var secondCallReturns bool
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		cb("content", "第一段")
		secondCallReturns = cb("content", "第二段")
		return `{"text":"第一段","tokens":1,"stop":"stop"}`, nil
	})
	_, err := Stream(context.Background(), directRequest(t, nil), func(kind, text string) bool {
		return false // 客户端断开
	})
	if err != nil {
		t.Fatalf("取消不该算推理失败: %v", err)
	}
	if secondCallReturns {
		t.Fatal("取消后增量回调必须返回 false（原生按返回值停止生成）")
	}
}

// TestContextCanceledAsError ctx 到期时错误要归一成 ctx 错误，便于 HTTP 层区分断连。
func TestContextCanceledAsError(t *testing.T) {
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		return "", errors.New("原生推理失败(4): 请求已取消")
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Direct(ctx, directRequest(t, nil)); !errors.Is(err, context.Canceled) {
		t.Fatalf("应返回 ctx 错误，实际: %v", err)
	}
}

// TestParseResultFallsBackToStreamedText 响应体缺正文时用流式累计兜底。
func TestParseResultFallsBackToStreamedText(t *testing.T) {
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		cb("content", "累计正文")
		return `{"tokens":2,"stop":"stop"}`, nil
	})
	result, err := Direct(context.Background(), directRequest(t, nil))
	if err != nil {
		t.Fatalf("推理失败: %v", err)
	}
	if result.Content != "累计正文" {
		t.Fatalf("正文兜底失效: %q", result.Content)
	}
}

// TestSplitThinkByMarkers 解析器失效时思考被混进正文，按标记拆回两个通道。
func TestSplitThinkByMarkers(t *testing.T) {
	think, content := Split("<|im_start|>assistant\n思考：先确认语气\n</think>\n正文在这里")
	if strings.TrimSpace(think) != "思考：先确认语气" {
		t.Fatalf("思考拆分不对: %q", think)
	}
	if strings.TrimSpace(content) != "正文在这里" {
		t.Fatalf("正文拆分不对: %q", content)
	}
}

// TestThinkSplitterStreamingHandlesSplitMarkers 收尾标记被增量切断时不能漏判。
func TestThinkSplitterStreamingHandlesSplitMarkers(t *testing.T) {
	var think, content strings.Builder
	splitter := NewThinkSplitter(func(kind, text string) {
		if kind == "think" {
			think.WriteString(text)
			return
		}
		content.WriteString(text)
	})
	splitter.Write("content", "<|im_start|>assistant\n")
	splitter.Write("content", "半句想")
	splitter.Write("content", "\u003c/th")
	splitter.Write("content", "ink\u003e\n答")
	splitter.Finish()
	if strings.TrimSpace(think.String()) != "半句想" {
		t.Fatalf("思考内容不对: %q", think.String())
	}
	if strings.TrimSpace(content.String()) != "答" {
		t.Fatalf("正文内容不对: %q", content.String())
	}
}

// TestNormalizeToolCalls 工具调用要补齐 id / type，外部客户端才能原样回传。
func TestNormalizeToolCalls(t *testing.T) {
	stubChat(t, func(model, body string, cb func(kind, text string) bool) (string, error) {
		return `{"text":"","stop":"tool_calls","tool_calls":[{"function":{"name":"portrait","arguments":"{}"}}]}`, nil
	})
	result, err := Direct(context.Background(), directRequest(t, nil))
	if err != nil {
		t.Fatalf("推理失败: %v", err)
	}
	var calls []map[string]any
	if err := json.Unmarshal(result.ToolCalls, &calls); err != nil {
		t.Fatalf("tool_calls 不是合法 JSON: %v", err)
	}
	if len(calls) != 1 || calls[0]["type"] != "function" || calls[0]["id"] == "" {
		t.Fatalf("工具调用没有补齐字段: %v", calls)
	}
}
