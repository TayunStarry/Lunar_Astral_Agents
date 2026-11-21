package llm

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const busyBody = `{"error":{"message":"当前模型访问量过大，请稍后重试","type":"","code":1305}}`
const concurrencyBody = `{"error":{"message":"您的账户已达到速率限制，请您控制请求频率","type":"","code":1302}}`
const rateLimit429Body = `{"error":{"message":"rate limit exceeded","type":"","code":429}}`
const okBody = `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`

// switchImmediatelyCase 断言：命中限流后只请求 1 次、立即返回错误、不原地等待。
func switchImmediatelyCase(t *testing.T, body string) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL: srv.URL, Model: "demo", ModelName: "demo", ProviderName: "test",
		MaxRetries: 3, RetryInterval: 1, Timeout: 5,
	})
	start := time.Now()
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "hi"}}); err == nil {
		t.Fatal("限流应返回错误，交给上层切换下一个模型")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("限流后应立即切换，请求数应为 1，实际 %d", got)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("限流不应原地等待（实测耗时 %v）", elapsed)
	}
}

func TestConcurrencyLimitSwitchesImmediately(t *testing.T) {
	switchImmediatelyCase(t, concurrencyBody)
}

func TestQuotaLimitSwitchesImmediately(t *testing.T) {
	switchImmediatelyCase(t, busyBody)
}

func TestHTTP429SwitchesImmediately(t *testing.T) {
	switchImmediatelyCase(t, rateLimit429Body)
}

// 日志类别要能区分 1302 / 1305 / 429，避免排查时都显示成"限流"。
func TestModelBusyCategory(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("API error: 您的账户已达到速率限制，请您控制请求频率 (type: , code: 1302)"), "限流-并发(1302)"},
		{fmt.Errorf("API error: 模型访问量过大 (type: , code: 1305)"), "限流-配额(1305)"},
		{fmt.Errorf("API error: rate limit exceeded (type: , code: 429)"), "限流-通用(429)"},
		{fmt.Errorf("API error: 系统繁忙"), "限流-繁忙"},
		{fmt.Errorf("API error: invalid parameter"), ""},
	}
	for _, c := range cases {
		if got := modelBusyCategory(c.err); got != c.want {
			t.Errorf("modelBusyCategory(%q)=%q，期望 %q", c.err, got, c.want)
		}
		if want := c.want != ""; isModelBusyError(c.err) != want {
			t.Errorf("isModelBusyError(%q)=%v，期望 %v", c.err, !want, want)
		}
	}
}

// 视觉链路命中限流同样立即返回，由 RandomVisionProvider 换下一个 VLM 模型：
// 只请求 1 次，不再按 1s/2s 退避重试。
func TestVisionRateLimitSwitchesImmediately(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"该模型当前访问量过大，请您稍后再试","code":1305}}`)
	}))
	defer srv.Close()

	p := NewOpenAIVisionProvider(VisionConfig{
		BaseURL: srv.URL, Model: "demo", MaxRetries: 3, Timeout: 5,
	})
	start := time.Now()
	if _, err := p.AnalyzeImage([]byte("not-an-image"), "描述"); err == nil {
		t.Fatal("限流应返回错误，交给上层切换下一个 VLM 模型")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("视觉链路限流后应立即切换，请求数应为 1，实际 %d", got)
	}
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("视觉链路限流不应原地等待（实测耗时 %v）", elapsed)
	}
}

// 1301 内容安全的现有行为不变：零等待、一次请求。
func TestContentSafetyStillZeroWait(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"系统检测到输入或生成内容可能包含不安全或敏感内容","type":"","code":1301}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL: srv.URL, Model: "demo", ModelName: "demo", ProviderName: "test",
		MaxRetries: 3, RetryInterval: 1, Timeout: 5,
	})
	start := time.Now()
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "敏感"}}); err == nil {
		t.Fatal("应返回内容安全错误")
	}
	if elapsed := time.Since(start); elapsed >= 200*time.Millisecond {
		t.Fatalf("内容安全不应等待（实测耗时 %v）", elapsed)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("内容安全只应请求 1 次，实际 %d", got)
	}
}

// 普通 400 参数错误：行为不变，仍按原有重试次数走，不受限流分支影响。
func TestOrdinary400Unchanged(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"invalid parameter: temperature","type":"invalid_request_error","code":1210}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL: srv.URL, Model: "demo", ModelName: "demo", ProviderName: "test",
		MaxRetries: 1, RetryInterval: 1, Timeout: 5,
	})
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "hi"}}); err == nil {
		t.Fatal("参数错误应返回失败")
	}
	if got := atomic.LoadInt32(&calls); got < 2 {
		t.Fatalf("普通 400 仍应按原逻辑重试，实际请求 %d 次", got)
	}
}
