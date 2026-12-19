package httpapi

// 直驱请求的取消与缓存凭据隔离。这里只验证 HTTP → host.DirectChat 契约，
// 不加载模型；真实引擎取消由原生 ABI 的既有取消路径负责。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
)

func TestDirectChatRequestIsolationAndCancel(t *testing.T) {
	resetKV(t)
	oldChat, hadChat := host.DirectChatFunc()
	t.Cleanup(func() {
		if hadChat {
			host.SetDirectChat(oldChat)
		} else {
			host.SetDirectChat(nil)
		}
	})

	type observed struct {
		Message  string
		CacheKey string
		Priority string
	}
	started := make(chan observed, 2)
	cancelled := make(chan struct{}, 1)
	host.SetDirectChat(func(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
		message := firstUserTextForIsolation(req.Messages)
		var key string
		if raw := req.Params["cache_key"]; len(raw) > 0 {
			_ = json.Unmarshal(raw, &key)
		}
		priority := string(req.Params["cache_priority"])
		started <- observed{Message: message, CacheKey: key, Priority: priority}
		if message == "cancel-me" {
			<-ctx.Done()
			cancelled <- struct{}{}
			return host.DirectResult{}, ctx.Err()
		}
		return host.DirectResult{Content: "ok:" + message, FinishReason: "stop"}, nil
	})

	// 无 kv_cache 凭据的网络请求不得继承任何 cache_key。
	recorder := postChat(t, `{"messages":[{"role":"user","content":"plain"}]}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("plain status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	first := <-started
	if first.Message != "plain" || first.CacheKey != "" || first.Priority != "" {
		t.Fatalf("无凭据请求意外携带缓存键: %+v", first)
	}

	// 两个不同对话根分配不同稳定键；相同根重复请求应复用同一键。
	rootA := `{"messages":[{"role":"user","content":"root-a"}],"include_kv_cache":true}`
	rootB := `{"messages":[{"role":"user","content":"root-b"}],"include_kv_cache":true}`
	responseA := postChat(t, rootA)
	responseB := postChat(t, rootB)
	if responseA.Code != http.StatusOK || responseB.Code != http.StatusOK {
		t.Fatalf("root statuses=%d,%d", responseA.Code, responseB.Code)
	}
	obsA, obsB := <-started, <-started
	if obsA.CacheKey == "" || obsB.CacheKey == "" || obsA.CacheKey == obsB.CacheKey {
		t.Fatalf("不同对话根缓存键未隔离: A=%+v B=%+v", obsA, obsB)
	}
	if obsA.Priority != "0" || obsB.Priority != "0" {
		t.Fatalf("网络 KV 优先级必须为 0: A=%+v B=%+v", obsA, obsB)
	}
	responseARepeat := postChat(t, rootA)
	if responseARepeat.Code != http.StatusOK {
		t.Fatalf("root-a repeat status=%d", responseARepeat.Code)
	}
	obsARepeat := <-started
	if obsARepeat.CacheKey != obsA.CacheKey {
		t.Fatalf("相同对话根缓存键漂移: first=%q repeat=%q", obsA.CacheKey, obsARepeat.CacheKey)
	}

	// 客户端取消必须传播到 DirectChat 的 context，且不能返回成功。
	request := httptest.NewRequest(http.MethodPost, "/agent/chat/completions",
		strings.NewReader(`{"messages":[{"role":"user","content":"cancel-me"}]}`))
	ctx, cancel := context.WithCancel(request.Context())
	request = request.WithContext(ctx)
	cancel()
	recorder = httptest.NewRecorder()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ChatHandler(recorder, request)
	}()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("客户端取消没有传播到 DirectChat")
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消后 HTTP handler 未返回")
	}
}

func firstUserTextForIsolation(raw json.RawMessage) string {
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		return ""
	}
	for _, message := range messages {
		if message.Role == "user" {
			return contentTextForIsolation(message.Content)
		}
	}
	return ""
}

func contentTextForIsolation(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var all strings.Builder
		for _, part := range parts {
			if part.Type == "text" {
				all.WriteString(part.Text)
			}
		}
		return all.String()
	}
	return ""
}
