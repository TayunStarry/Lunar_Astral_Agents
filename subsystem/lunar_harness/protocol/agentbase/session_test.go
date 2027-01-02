package agentbase

import (
	"context"
	"testing"
	"time"
)

func TestExclusiveSessionBlocksNormalStreamAndAllowsSessionCalls(t *testing.T) {
	started := make(chan string, 4)
	SetNativeChat(func(_ context.Context, req StreamRequest, _ func(kind, text string)) (Reply, error) {
		started <- req.Role
		return Reply{Text: "ok"}, nil
	})
	defer SetNativeChat(nil)

	sessionCtx, releaseSession, err := BeginExclusiveInference(context.Background())
	if err != nil {
		t.Fatalf("进入独占会话失败: %v", err)
	}

	normalDone := make(chan error, 1)
	go func() {
		_, err := Stream(context.Background(), StreamRequest{
			Model:     "default_reasoning",
			Role:      "普通对话",
			HoldLease: true,
			Silent:    true,
			Messages:  []Message{{Role: "user", Content: "你好"}},
		})
		normalDone <- err
	}()

	select {
	case role := <-started:
		releaseSession()
		t.Fatalf("独占会话期间普通调用被放行: role=%s", role)
	case <-time.After(60 * time.Millisecond):
	}

	sessionDone := make(chan error, 1)
	go func() {
		_, err := Stream(sessionCtx, StreamRequest{
			Model:     "default_reasoning",
			Role:      "记忆整理",
			HoldLease: true,
			Silent:    true,
			Messages:  []Message{{Role: "user", Content: "整理记忆"}},
		})
		sessionDone <- err
	}()
	select {
	case role := <-started:
		if role != "记忆整理" {
			releaseSession()
			t.Fatalf("会话内调用角色异常: %s", role)
		}
	case <-time.After(time.Second):
		releaseSession()
		t.Fatal("会话内调用被门闸阻塞")
	}
	select {
	case err := <-sessionDone:
		if err != nil {
			releaseSession()
			t.Fatalf("会话内调用失败: %v", err)
		}
	case <-time.After(time.Second):
		releaseSession()
		t.Fatal("会话内调用未返回")
	}

	releaseSession()
	select {
	case role := <-started:
		if role != "普通对话" {
			t.Fatalf("释放独占后执行的角色异常: %s", role)
		}
	case <-time.After(time.Second):
		t.Fatal("独占释放后普通调用未被唤醒")
	}
	select {
	case err := <-normalDone:
		if err != nil {
			t.Fatalf("普通调用失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("普通调用未返回")
	}
}

func TestExclusiveSessionWaitsForActiveNormalStream(t *testing.T) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	SetNativeChat(func(_ context.Context, _ StreamRequest, _ func(kind, text string)) (Reply, error) {
		close(entered)
		<-unblock
		return Reply{Text: "ok"}, nil
	})
	defer SetNativeChat(nil)

	normalDone := make(chan error, 1)
	go func() {
		_, err := Stream(context.Background(), StreamRequest{
			Model:     "default_reasoning",
			Role:      "普通对话",
			HoldLease: true,
			Silent:    true,
			Messages:  []Message{{Role: "user", Content: "想一会儿"}},
		})
		normalDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("普通调用未开始")
	}

	sessionReady := make(chan func(), 1)
	go func() {
		_, release, err := BeginExclusiveInference(context.Background())
		if err == nil {
			sessionReady <- release
		}
	}()
	select {
	case release := <-sessionReady:
		release()
		t.Fatal("独占会话在普通调用进行中不应生效")
	case <-time.After(60 * time.Millisecond):
	}

	close(unblock)
	select {
	case err := <-normalDone:
		if err != nil {
			t.Fatalf("普通调用失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("普通调用未返回")
	}
	select {
	case release := <-sessionReady:
		release()
	case <-time.After(time.Second):
		t.Fatal("普通调用结束后独占会话未生效")
	}
}
