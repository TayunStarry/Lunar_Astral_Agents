package persona

// tick_systems.go 内建 Tick 体系适配器（小憩 / 对话 / 生活）。
//
// 所有体系都向同一个调度器注册，由调度器统一保证「同一时刻只有一条体系执行一个原子步骤」。
// 外部推理由引擎直驱（protocol/agentbase.Direct），不在 Tick 体系内。

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/chain/life"
)

// asyncStep 后台步骤执行器：同一时刻最多一个步骤在途。
//
// 生活的单步可能包含几十秒到几分钟的模型调用。同步执行会一直占着
// 调度器的忙碌标记，把对话和其他链一起挡住；放到后台后，Run 立即返回，
// Ready 在步骤结束前保持 false，其他链可以正常推进。
type asyncStep struct {
	running atomic.Bool
	wg      sync.WaitGroup
	mu      sync.Mutex
	cancel  context.CancelFunc
}

func newAsyncStep() *asyncStep { return &asyncStep{} }

// active 报告是否已有步骤在途。
func (a *asyncStep) active() bool { return a.running.Load() }

// start 启动一个后台步骤；已有步骤在途时直接忽略本次触发。
func (a *asyncStep) start(ctx context.Context, step func(context.Context) error, onError func(error)) {
	if !a.running.CompareAndSwap(false, true) {
		return
	}
	stepCtx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	a.cancel = cancel
	a.mu.Unlock()
	a.wg.Add(1)
	go func() {
		defer func() {
			a.mu.Lock()
			a.cancel = nil
			a.mu.Unlock()
			cancel()
			a.running.Store(false)
			a.wg.Done()
		}()
		if err := step(stepCtx); err != nil && onError != nil {
			onError(err)
		}
	}()
}

// cancelCurrent 取消当前在途步骤（开发者模式切换时中止生活链推理）。
func (a *asyncStep) cancelCurrent() {
	if a == nil {
		return
	}
	a.mu.Lock()
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// wait 等待在途步骤结束；超时返回 false。
func (a *asyncStep) wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

type dialogueSystem struct{}

func (dialogueSystem) ID() string     { return "dialogue" }
func (dialogueSystem) Priority() int  { return 300 }
func (dialogueSystem) IdleReset() int { return dialogueIdleReset }

// napSystem 小憩体系：记忆整理的唯一入口。
//
// 优先级高于对话与生活：当前回合或生活步骤结束后，若有到期的记忆整理任务，
// 先进入小憩独占推理槽，把记忆整理任务连续完成后才轮到其他推理。
// 生活步骤在途时不启动，避免和生活的异步模型调用重叠；推理门闸再兜底拦截其他调用。
type napSystem struct{ life *asyncStep }

func newNapSystem(lifeStep *asyncStep) napSystem { return napSystem{life: lifeStep} }

func (napSystem) ID() string     { return "memory_nap" }
func (napSystem) Priority() int  { return 350 }
func (napSystem) IdleReset() int { return memoryNapIdleReset }

func (s napSystem) Ready(snapshot TickSnapshot) (bool, string) {
	if s.life != nil && s.life.active() {
		return false, ""
	}
	if snapshot.RotationDue > 0 {
		return true, fmt.Sprintf("待整理记忆 %d 批", snapshot.RotationDue)
	}
	return false, ""
}

func (napSystem) Run(ctx context.Context) error {
	return runMemoryNap(ctx)
}

func (dialogueSystem) Ready(snapshot TickSnapshot) (bool, string) {
	if snapshot.Unread > 0 {
		return true, fmt.Sprintf("未读消息 %d 条", snapshot.Unread)
	}
	return false, ""
}

func (dialogueSystem) Run(ctx context.Context) error {
	incoming := pullContext()
	if len(incoming) == 0 {
		return nil
	}
	runDialogueTurn(incoming)
	return nil
}

type lifeSystem struct{ step *asyncStep }

// newLifeSystem 创建异步推进的生活体系：创作等长事件不独占 Tick。
func newLifeSystem() lifeSystem {
	step := newAsyncStep()
	lifeStepInstance.Store(step)
	return lifeSystem{step: step}
}

// lifeStepInstance 暴露生活链在途步骤句柄，供开发者模式切换时取消。
var lifeStepInstance atomic.Pointer[asyncStep]

func (lifeSystem) ID() string     { return "life" }
func (lifeSystem) Priority() int  { return 100 }
func (lifeSystem) IdleReset() int { return lifeIdleReset }

func (s lifeSystem) Ready(snapshot TickSnapshot) (bool, string) {
	if s.step != nil && s.step.active() {
		return false, ""
	}
	// 有未读消息时先回应消息：空闲唤醒只在空档发出，避免和人格回合抢话。
	if snapshot.Unread > 0 {
		return false, ""
	}
	if snapshot.IdleTicks >= life.IdleThreshold() {
		return true, "空闲冷却到期"
	}
	return false, ""
}

func (s lifeSystem) Run(ctx context.Context) error {
	if s.step == nil {
		return life.Step(ctx)
	}
	s.step.start(ctx, life.Step, func(err error) { logTickError("life", err) })
	return nil
}

// StepActive 报告生活步骤是否在途。
func (s lifeSystem) StepActive() bool {
	return s.step != nil && s.step.active()
}

// WaitStep 退出时等待在途的生活步骤收尾。
func (s lifeSystem) WaitStep(timeout time.Duration) bool {
	if s.step == nil {
		return true
	}
	return s.step.wait(timeout)
}
