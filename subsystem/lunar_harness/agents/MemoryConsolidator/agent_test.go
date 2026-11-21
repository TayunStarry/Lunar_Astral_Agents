package MemoryConsolidator

// agent_test.go 记忆整合的请求契约与工具结果解析。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// TestConsolidateSubmitsMergeTool 校验合并结果必须通过工具调用提交。
func TestConsolidateSubmitsMergeTool(t *testing.T) {
	var got struct {
		Tools      []map[string]any `json:"tools"`
		ToolChoice string           `json:"tool_choice"`
		Extra      map[string]any   `json:"chat_template_kwargs"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("解析整合请求失败: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",` +
				`"function":{"name":"` + mergeToolName + `","arguments":"{\"content\":\"月华昨天看了《宇宙探索编辑部》，说很喜欢。\"}"}}]}}]}` + "\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer server.Close()
	useEndpoint(t, server.URL)

	result, err := Consolidate(context.Background(), Request{Contents: []string{
		"月华昨天看了《宇宙探索编辑部》",
		"月华说她很喜欢《宇宙探索编辑部》",
	}})
	if err != nil {
		t.Fatalf("整合失败: %v", err)
	}
	if result.Discard || result.Content != "月华昨天看了《宇宙探索编辑部》，说很喜欢。" {
		t.Fatalf("整合结果不正确: %+v", result)
	}
	if len(got.Tools) != 2 {
		t.Fatalf("应下发两个整合工具，实际 %d 个", len(got.Tools))
	}
	if got.ToolChoice != "required" {
		t.Fatalf("工具选择模式应为 required，实际 %q", got.ToolChoice)
	}
	if enabled, ok := got.Extra["enable_thinking"]; !ok || enabled != false {
		t.Fatalf("整合请求未关闭思考: %+v", got.Extra)
	}
}

// TestConsolidateDiscardsWithoutSubstantiveContent 校验无可整理正文时返回舍弃决定。
func TestConsolidateDiscardsWithoutSubstantiveContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[` +
			`{"id":"call_1","type":"function","function":{"name":"` + discardToolName + `","arguments":"{\"reason\":\"只有表情和符号，没有明确正文\"}"}}]}}]}`))
	}))
	defer server.Close()
	useEndpoint(t, server.URL)

	result, err := Consolidate(context.Background(), Request{Contents: []string{"😀😀", "👍"}})
	if err != nil {
		t.Fatalf("舍弃判定失败: %v", err)
	}
	if !result.Discard || result.Reason != "只有表情和符号，没有明确正文" {
		t.Fatalf("舍弃结果不正确: %+v", result)
	}
}

// TestDecisionFromReplyRejectsUnusableOutput 校验未调用工具或正文不可用的输出会被拒绝。
func TestDecisionFromReplyRejectsUnusableOutput(t *testing.T) {
	cases := []struct {
		name  string
		reply agentbase.Reply
	}{
		{name: "未调用工具", reply: agentbase.Reply{Text: "合并后的正文"}},
		{name: "未知工具", reply: agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
			Function: agentbase.ToolFunction{Name: "unknown_tool", Arguments: `{}`},
		}}}},
		{name: "合并正文只有符号", reply: agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
			Function: agentbase.ToolFunction{Name: mergeToolName, Arguments: `{"content":"！！！..."}`},
		}}}},
		{name: "合并参数不是 JSON", reply: agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
			Function: agentbase.ToolFunction{Name: mergeToolName, Arguments: `content`},
		}}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := decisionFromReply(testCase.reply); err == nil {
				t.Fatal("不可用的模型输出应返回错误")
			}
		})
	}
}

// useEndpoint 临时注入假模型端点并清理缓存。
func useEndpoint(t *testing.T, url string) {
	t.Helper()
	agentbase.SetModelEndpointProvider(func() agentbase.ModelEndpoint {
		return agentbase.ModelEndpoint{URL: url, Model: "test-model"}
	})
	agentbase.ResetModelCache()
	t.Cleanup(func() {
		agentbase.SetModelEndpointProvider(nil)
		agentbase.ResetModelCache()
	})
}
