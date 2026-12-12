package agentbase

// core_test.go 兼容入口必须把智能体标识透传下去：
// 标识决定 cache_key 与计量桶名，缺了就回落到角色名（中文显示名），
// 计量表与热点名单里就会冒出汉字。

import (
	"context"
	"testing"
)

func TestChatOptionsAgentReachesCacheKey(t *testing.T) {
	var gotKey string
	SetNativeChat(func(_ context.Context, req StreamRequest, _ func(kind, text string)) (Reply, error) {
		gotKey, _ = req.Extra["cache_key"].(string)
		return Reply{Text: "ok", Usage: &Usage{Prompt: 10, Completion: 2}}, nil
	})
	defer SetNativeChat(nil)

	text, err := ChatWithRetryOptions("视觉理解",
		[]Message{{Role: "user", Content: "这张图里有什么"}}, nil, "测试",
		ChatOptions{Agent: "vision", HoldLease: true})
	if err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if text != "ok" {
		t.Fatalf("未取回正文: %q", text)
	}
	if gotKey != "vision" {
		t.Fatalf("cache_key = %q，期望智能体标识 vision 而不是显示名", gotKey)
	}
}

// 未填标识时才回落到角色名：尚未声明 ID 的调用方依赖这条兜底。
func TestChatOptionsWithoutAgentFallsBackToRole(t *testing.T) {
	var gotKey string
	SetNativeChat(func(_ context.Context, req StreamRequest, _ func(kind, text string)) (Reply, error) {
		gotKey, _ = req.Extra["cache_key"].(string)
		return Reply{Text: "ok", Usage: &Usage{Prompt: 10, Completion: 2}}, nil
	})
	defer SetNativeChat(nil)

	if _, err := ChatWithRetryOptions("通用智能",
		[]Message{{Role: "user", Content: "你好"}}, nil, "测试",
		ChatOptions{HoldLease: true}); err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if gotKey != "通用智能" {
		t.Fatalf("cache_key = %q，期望回落到角色名", gotKey)
	}
}
