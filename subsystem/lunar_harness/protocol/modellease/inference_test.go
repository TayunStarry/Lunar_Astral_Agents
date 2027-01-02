package modellease

import (
	"context"
	"testing"
	"time"
)

func TestExclusiveInferenceWaitsForSharedCallsAndBlocksNewOnes(t *testing.T) {
	releaseShared, err := AcquireSharedInference(context.Background())
	if err != nil {
		t.Fatalf("获取共享许可失败: %v", err)
	}

	type acquired struct {
		ctx     context.Context
		release func()
		err     error
	}
	exclusiveCh := make(chan acquired, 1)
	go func() {
		ctx, release, err := BeginExclusiveInference(context.Background())
		exclusiveCh <- acquired{ctx: ctx, release: release, err: err}
	}()

	// 独占会话必须等已经在途的普通调用结束。
	select {
	case got := <-exclusiveCh:
		if got.release != nil {
			got.release()
		}
		t.Fatal("独占会话应在共享调用结束前保持等待")
	case <-time.After(40 * time.Millisecond):
	}

	releaseShared()
	var got acquired
	select {
	case got = <-exclusiveCh:
	case <-time.After(time.Second):
		t.Fatal("共享调用结束后独占会话未启动")
	}
	if got.err != nil {
		t.Fatalf("独占会话启动失败: %v", got.err)
	}
	if !InExclusiveInference(got.ctx) {
		t.Fatal("会话上下文应处于独占状态")
	}

	// 嵌套进入同一会话不重复占用。
	nestedCtx, nestedRelease, err := BeginExclusiveInference(got.ctx)
	if err != nil || !InExclusiveInference(nestedCtx) {
		t.Fatalf("嵌套独占会话异常: ctx=%v err=%v", nestedCtx, err)
	}
	nestedRelease()

	// 独占期间新的普通调用必须等待。
	sharedDone := make(chan error, 1)
	go func() {
		release, err := AcquireSharedInference(context.Background())
		if err == nil {
			release()
		}
		sharedDone <- err
	}()
	select {
	case err := <-sharedDone:
		t.Fatalf("独占期间普通调用不应放行: err=%v", err)
	case <-time.After(40 * time.Millisecond):
	}

	got.release()
	got.release() // 重复释放安全
	if InExclusiveInference(got.ctx) {
		t.Fatal("释放后会话上下文不应再被视为独占")
	}
	select {
	case err := <-sharedDone:
		if err != nil {
			t.Fatalf("独占释放后普通调用失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("独占释放后普通调用未被唤醒")
	}
}

func TestExclusiveInferencePendingBlocksNewSharedCalls(t *testing.T) {
	releaseShared, err := AcquireSharedInference(context.Background())
	if err != nil {
		t.Fatalf("获取共享许可失败: %v", err)
	}
	exclusiveDone := make(chan func(), 1)
	go func() {
		_, release, err := BeginExclusiveInference(context.Background())
		if err == nil {
			exclusiveDone <- release
		}
	}()
	// 等独占申请进入排队。
	deadline := time.Now().Add(time.Second)
	for {
		exclusiveGate.mu.Lock()
		waiters := exclusiveGate.waiters
		exclusiveGate.mu.Unlock()
		if waiters > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("独占申请未进入等待队列")
		}
		time.Sleep(time.Millisecond)
	}

	sharedDone := make(chan error, 1)
	go func() {
		release, err := AcquireSharedInference(context.Background())
		if err == nil {
			release()
		}
		sharedDone <- err
	}()
	select {
	case err := <-sharedDone:
		t.Fatalf("独占在等待时普通调用不应插队: err=%v", err)
	case <-time.After(40 * time.Millisecond):
	}

	releaseShared()
	var releaseExclusive func()
	select {
	case releaseExclusive = <-exclusiveDone:
	case <-time.After(time.Second):
		t.Fatal("独占申请未在共享调用结束后生效")
	}
	select {
	case err := <-sharedDone:
		t.Fatalf("独占生效后普通调用不应放行: err=%v", err)
	case <-time.After(20 * time.Millisecond):
	}
	releaseExclusive()
	select {
	case err := <-sharedDone:
		if err != nil {
			t.Fatalf("释放后普通调用失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("释放后普通调用未被唤醒")
	}
}

func TestExclusiveInferenceCancelWhileWaiting(t *testing.T) {
	releaseShared, err := AcquireSharedInference(context.Background())
	if err != nil {
		t.Fatalf("获取共享许可失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, release, err := BeginExclusiveInference(ctx)
		if err == nil {
			release()
		}
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("取消后的独占申请应返回错误")
		}
	case <-time.After(time.Second):
		t.Fatal("取消后独占申请未退出")
	}
	releaseShared()

	// 取消后门闸不能留下任何阻塞状态。
	release, err := AcquireSharedInference(context.Background())
	if err != nil {
		t.Fatalf("取消清理后普通调用失败: %v", err)
	}
	release()
}

func TestExclusiveInferenceSharedCancel(t *testing.T) {
	_, releaseExclusive, err := BeginExclusiveInference(context.Background())
	if err != nil {
		t.Fatalf("进入独占会话失败: %v", err)
	}
	defer releaseExclusive()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		release, err := AcquireSharedInference(ctx)
		if err == nil {
			release()
		}
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("取消后的普通调用应返回错误")
		}
	case <-time.After(time.Second):
		t.Fatal("取消后普通调用未退出")
	}
}
