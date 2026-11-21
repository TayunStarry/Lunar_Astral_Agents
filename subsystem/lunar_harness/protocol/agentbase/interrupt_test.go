package agentbase

// interrupt_test.go 人工强制中断：取消当前流式请求后必须用同一份请求重新推理。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestInterruptCurrentRestartsInference 第一次请求被中断，第二次请求正常返回。
func TestInterruptCurrentRestartsInference(t *testing.T) {
	var (
		mu       sync.Mutex
		requests int
		once     sync.Once
	)
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		index := requests
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if index == 1 {
			once.Do(func() { close(started) })
			for {
				select {
				case <-r.Context().Done():
					return
				default:
				}
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"旧\"}}]}\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"新结果\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer server.Close()

	restoreModelEndpoint(t, server.URL, "test-model")

	type outcome struct {
		reply Reply
		err   error
	}
	restarts := 0
	done := make(chan outcome, 1)
	go func() {
		reply, err := Stream(context.Background(), StreamRequest{
			Role:     "测试智能体",
			Messages: []Message{{Role: "user", Content: "请回答"}},
			OnRestart: func() {
				restarts++
			},
		})
		done <- outcome{reply: reply, err: err}
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("模型请求未开始")
	}

	role, ok := ActiveModelRole()
	if !ok || role != "测试智能体" {
		t.Fatalf("进行中的模型调用角色不符: %q, ok=%v", role, ok)
	}

	roles := InterruptAll()
	if len(roles) != 1 || roles[0] != "测试智能体" {
		t.Fatalf("中断回执不符: %v", roles)
	}

	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("重启后的推理失败: %v", result.err)
		}
		if result.reply.Text != "新结果" {
			t.Fatalf("重启后应使用第二次请求的结果，实际 %q", result.reply.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("重启后的推理没有返回")
	}

	if restarts != 1 {
		t.Fatalf("OnRestart 应调用 1 次，实际 %d 次", restarts)
	}
	mu.Lock()
	total := requests
	mu.Unlock()
	if total < 2 {
		t.Fatalf("应至少发起 2 次模型请求，实际 %d 次", total)
	}
}

// TestInterruptAllWithoutActiveCall 没有进行中的推理时返回空切片。
func TestInterruptAllWithoutActiveCall(t *testing.T) {
	if roles := InterruptAll(); len(roles) != 0 {
		t.Fatalf("空闲时不应中断任何调用，实际返回角色 %v", roles)
	}
}
