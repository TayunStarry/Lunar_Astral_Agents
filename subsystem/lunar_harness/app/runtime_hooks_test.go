package app

// runtime_hooks_test.go 验证控制台运行时状态的热路径契约：
// 渲染帧只读缓存，缓存必须在钩子挂上之前就已经有内容。

import (
	"testing"
	"time"
)

// TestRuntimeStatusCachePrimedBeforeHook 首帧之前必须已有快照。
//
// 控制台默认停在「推理实况」屏，第一帧就会调用注入的钩子；如果缓存要到第一次
// 刷新（250ms 后）才有内容，首帧就会显示成「引擎未就绪」。
func TestRuntimeStatusCachePrimedBeforeHook(t *testing.T) {
	startRuntimeStatusCache()
	defer stopRuntimeStatusCache()

	if runtimeStatusCache.Load() == nil {
		t.Fatal("注入钩子前必须已建立运行时状态快照")
	}
	// 钩子读到的必须就是缓存里的那份，不再是实时查询。
	if got, want := currentRuntimeStatus(), *runtimeStatusCache.Load(); got.Enabled != want.Enabled || got.Backend != want.Backend {
		t.Fatalf("钩子没有读缓存: got=%+v want=%+v", got, want)
	}
}

// TestRuntimeStatusHookDoesNotBlockOnEngine 渲染路径不得因为引擎侧的任何等待而停帧。
//
// 这条用「钩子响应时间」间接守住：钩子只做一次原子读与结构拷贝，几千次调用
// 也必须在一帧的预算内跑完。任何把它改回实时查询（进而可能等推理锁）的改动都会
// 让耗时数量级变大。
func TestRuntimeStatusHookDoesNotBlockOnEngine(t *testing.T) {
	startRuntimeStatusCache()
	defer stopRuntimeStatusCache()

	const rounds = 5000
	started := time.Now()
	for i := 0; i < rounds; i++ {
		_ = currentRuntimeStatus()
	}
	elapsed := time.Since(started)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("%d 次渲染读取耗时 %s：渲染路径疑似又跨进了运行时", rounds, elapsed)
	}
}
