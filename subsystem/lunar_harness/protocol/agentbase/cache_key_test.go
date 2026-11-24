package agentbase

// cache_key 走进程内推理时必须随 Extra 交给原生实现：
// 请求体 payload 只用于 HTTP 路径，原生调用看不到它。

import (
	"context"
	"testing"
)

func TestNativeRequestCarriesCacheKey(t *testing.T) {
	var gotKey string
	SetNativeChat(func(_ context.Context, req StreamRequest, _ func(kind, text string)) (Reply, error) {
		gotKey, _ = req.Extra["cache_key"].(string)
		return Reply{Text: "ok", Usage: &Usage{Prompt: 10, Completion: 2}}, nil
	})
	defer SetNativeChat(nil)

	if _, err := Stream(context.Background(), StreamRequest{
		Model:     "primary_reasoning",
		Role:      "月华",
		Agent:     "dialogue",
		HoldLease: true,
		Silent:    true,
		Messages:  []Message{{Role: "user", Content: "你好"}},
	}); err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if gotKey != "dialogue" {
		t.Fatalf("原生请求未携带 cache_key: %q", gotKey)
	}
}

func TestNativeRequestCacheKeyFallsBackToRole(t *testing.T) {
	var gotKey string
	SetNativeChat(func(_ context.Context, req StreamRequest, _ func(kind, text string)) (Reply, error) {
		gotKey, _ = req.Extra["cache_key"].(string)
		return Reply{Text: "ok", Usage: &Usage{Prompt: 10, Completion: 2}}, nil
	})
	defer SetNativeChat(nil)

	if _, err := Stream(context.Background(), StreamRequest{
		Model:     "primary_reasoning",
		Role:      "月华",
		HoldLease: true,
		Silent:    true,
		Messages:  []Message{{Role: "user", Content: "你好"}},
	}); err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if gotKey != "月华" {
		t.Fatalf("cache_key 未回退到角色名: %q", gotKey)
	}
}
