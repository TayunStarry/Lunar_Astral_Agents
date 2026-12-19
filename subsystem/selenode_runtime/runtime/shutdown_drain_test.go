package runtime

import (
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/native"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

// TestShutdownDrainsInflight 验证 Shutdown 会先拒绝新调用，并等待在途原生调用结束后才返回。
func TestShutdownDrainsInflight(t *testing.T) {
	mu.Lock()
	lib = &native.Library{}
	sched = &scheduler.Scheduler{}
	shuttingDown = false
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		cfg, modelConfigPath, lib, sched, stopCh = nil, "", nil, nil, nil
		kvCatalog, kvCatalogErr = nil, nil
		backendSummaryJSON = ""
		shuttingDown = false
		mu.Unlock()
	})

	s, l, ok := pinEngine()
	if !ok || s == nil || l == nil {
		t.Fatal("引擎就绪时 pinEngine 应成功")
	}

	done := make(chan struct{})
	go func() {
		Shutdown()
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.RLock()
		closing := shuttingDown
		mu.RUnlock()
		if closing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Shutdown 未进入关闭态")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, _, ok := pinEngine(); ok {
		t.Fatal("关闭态下 pinEngine 不应放行新调用")
	}
	select {
	case <-done:
		t.Fatal("在途调用未结束时 Shutdown 就已返回")
	default:
	}

	leaveEngine()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("在途调用结束后 Shutdown 仍未返回")
	}
}
