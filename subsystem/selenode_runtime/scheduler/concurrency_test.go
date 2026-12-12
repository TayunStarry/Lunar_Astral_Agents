package scheduler

// concurrency_test.go 验证「推理在跑时，观测与控制面仍然立刻有回执」这条契约。
//
// 这里用假原生库替身模拟一次长推理：Acquire 拿到的 release 不调用，就等于
// 一次生成正占着槽位。控制台每帧读取状态、HTTP 状态端点、其它槽位的装载与卸载、
// 以及对同一槽位的限时控制指令，都必须在这个「推理中」窗口里正常返回。

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/native"
)

// fakeLibrary 可编排的原生库替身：装载/卸载记账，从不真的碰设备。
type fakeLibrary struct {
	mu      sync.Mutex
	next    native.Handle
	loads   int64
	unloads int64
}

// LoadModel 分配一个自增句柄。
func (f *fakeLibrary) LoadModel(id, paramsJSON string) (native.Handle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.loads++
	return f.next, nil
}

// UnloadModel 记账卸载。
func (f *fakeLibrary) UnloadModel(h native.Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unloads++
	return nil
}

// BackendInfo 显存查询不可用：测试里的模型都走 CPU 后端，不会走显存等待分支。
func (f *fakeLibrary) BackendInfo() (string, error) {
	return "", fmt.Errorf("测试替身无后端信息")
}

// chatModel 生成槽的主模型（cpu 后端：跳过显存归还等待，测试保持毫秒级）。
func chatModel() hconfig.Model {
	return hconfig.Model{ID: "chat", Kind: "text", Slot: hconfig.SlotGPUGenerate}
}

// ttsModel 语音槽模型，用来验证「别的槽位不被推理阻塞」。
func ttsModel() hconfig.Model {
	return hconfig.Model{ID: "tts", Kind: hconfig.KindTTS, Slot: hconfig.SlotTTS}
}

// newTestScheduler 构造一个只含测试模型的调度器。
func newTestScheduler(t *testing.T, models ...hconfig.Model) *Scheduler {
	t.Helper()
	s, err := New(&hconfig.File{Models: models}, &fakeLibrary{})
	if err != nil {
		t.Fatalf("创建调度器失败: %v", err)
	}
	return s
}

// waitGroupWithin 在 deadline 内等 wg 结束；超时返回 false（不会挂死测试）。
func waitGroupWithin(wg *sync.WaitGroup, deadline time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(deadline):
		return false
	}
}

// waitUntil 轮询等待条件成立。
func waitUntil(deadline time.Duration, cond func() bool) bool {
	limit := time.Now().Add(deadline)
	for time.Now().Before(limit) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// TestObservationDoesNotWaitForInference 推理全程观测（状态 / 在位查询 / 快照）都必须立刻返回。
func TestObservationDoesNotWaitForInference(t *testing.T) {
	s := newTestScheduler(t, chatModel(), ttsModel())
	h, release, err := s.Acquire("chat")
	if err != nil {
		t.Fatalf("装载失败: %v", err)
	}
	// 不调用 release：此刻等同一次生成正占着 gpu_generate 槽。
	defer release()

	if got, ok := s.Peek("chat"); !ok || got != h {
		t.Fatalf("推理期间在位查询应命中句柄 %d，实际 %d（%v）", h, got, ok)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if len(s.Status()) == 0 {
					t.Errorf("状态列表不应为空")
					return
				}
				s.Peek("chat")
				s.Snapshot()
			}
		}()
	}
	if !waitGroupWithin(&wg, 2*time.Second) {
		t.Fatal("推理期间观测被阻塞：状态查询必须只读快照，不得等待推理")
	}
}

// TestOtherSlotNotBlockedByInference 一个槽位在推理时，另一个槽位的装载与卸载必须照常完成。
func TestOtherSlotNotBlockedByInference(t *testing.T) {
	s := newTestScheduler(t, chatModel(), ttsModel())
	_, release, err := s.Acquire("chat")
	if err != nil {
		t.Fatalf("装载失败: %v", err)
	}
	defer release()

	started := time.Now()
	_, releaseTTS, err := s.Acquire("tts")
	if err != nil {
		t.Fatalf("推理期间装载其它槽位失败: %v", err)
	}
	releaseTTS()
	unloaded, err := s.Unload("tts")
	if err != nil || !unloaded {
		t.Fatalf("推理期间卸载其它槽位失败: unloaded=%v err=%v", unloaded, err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("其它槽位被推理阻塞了 %s：槽位之间不应共享锁", elapsed)
	}
}

// TestBusySlotControlFailsFast 同一槽位正忙时，限时控制指令要立刻回 ErrSlotBusy，而不是挂到推理结束。
func TestBusySlotControlFailsFast(t *testing.T) {
	s := newTestScheduler(t, chatModel(), ttsModel())
	_, release, err := s.Acquire("chat")
	if err != nil {
		t.Fatalf("装载失败: %v", err)
	}
	defer release()

	started := time.Now()
	if _, _, err := s.TryAcquire("chat", 30*time.Millisecond); !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("同槽位限时装载应返回 ErrSlotBusy，实际 %v", err)
	}
	if _, err := s.TryUnloadSlot(hconfig.SlotGPUGenerate, 30*time.Millisecond); !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("同槽位限时卸载应返回 ErrSlotBusy，实际 %v", err)
	}
	if _, err := s.TryUnload("chat", 30*time.Millisecond); !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("同槽位限时卸载模型应返回 ErrSlotBusy，实际 %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("限时控制指令没有在预算内返回（耗时 %s）", elapsed)
	}
}

// TestSnapshotRefresherPublishesState 后台刷新必须把在位变化反映到快照里。
func TestSnapshotRefresherPublishesState(t *testing.T) {
	s := newTestScheduler(t, chatModel(), ttsModel())
	stop := make(chan struct{})
	s.StartSnapshotRefresher(stop)
	defer func() {
		close(stop)
		s.StopSnapshotRefresher()
	}()

	_, release, err := s.Acquire("chat")
	if err != nil {
		t.Fatalf("装载失败: %v", err)
	}

	loaded := func() bool {
		for _, st := range s.Snapshot() {
			if st.Slot == hconfig.SlotGPUGenerate {
				return st.Loaded && st.Model == "chat"
			}
		}
		return false
	}
	if !waitUntil(2*time.Second, loaded) {
		t.Fatalf("快照没有反映在位模型: %+v", s.Snapshot())
	}

	release()
	if _, err := s.Unload("chat"); err != nil {
		t.Fatalf("卸载失败: %v", err)
	}
	if !waitUntil(2*time.Second, func() bool {
		for _, st := range s.Snapshot() {
			if st.Slot == hconfig.SlotGPUGenerate {
				return !st.Loaded
			}
		}
		return false
	}) {
		t.Fatalf("快照没有反映卸载: %+v", s.Snapshot())
	}
}

// TestControlPlaneStaysResponsiveUnderLoad 模拟控制台与 HTTP 的访问节奏，
// 在推理反复进出槽位的同时持续观测 + 操作其它槽位，任何一次都必须快速返回。
func TestControlPlaneStaysResponsiveUnderLoad(t *testing.T) {
	s := newTestScheduler(t, chatModel(), ttsModel())

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// 推理侧：反复「生成」并短暂占用槽位。
	var inferences int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, release, err := s.Acquire("chat")
			if err != nil {
				t.Errorf("推理侧装载失败: %v", err)
				return
			}
			atomic.AddInt64(&inferences, 1)
			time.Sleep(2 * time.Millisecond) // 相当于一次生成
			release()
		}
	}()

	// 控制面：状态轮询（TUI 每帧 / HTTP 状态端点）。
	// 断言单次观测的耗时上限——被推理锁挡住的话这里会长时间停住。
	var maxObserve int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			started := time.Now()
			s.Status()
			s.Snapshot()
			s.Peek("chat")
			if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
				t.Errorf("一次观测耗时 %s：被推理阻塞", elapsed)
				return
			}
			if elapsed := int64(time.Since(started)); elapsed > maxObserve {
				atomic.StoreInt64(&maxObserve, elapsed)
			}
			time.Sleep(time.Millisecond)
		}
	}()

	// 控制面：另一个槽位反复装载 / 卸载，永不等待 gpu 槽的推理。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, release, err := s.Acquire("tts")
			if err != nil {
				t.Errorf("其它槽位装载失败: %v", err)
				return
			}
			release()
			if _, err := s.Unload("tts"); err != nil {
				t.Errorf("其它槽位卸载失败: %v", err)
				return
			}
		}
	}()

	time.Sleep(300 * time.Millisecond)
	close(stop)
	if !waitGroupWithin(&wg, 3*time.Second) {
		t.Fatal("控制面在推理负载下失去响应（疑似死锁）")
	}
	if atomic.LoadInt64(&inferences) == 0 {
		t.Fatal("推理侧没有任何一次执行，测试没有覆盖到并发窗口")
	}
}
