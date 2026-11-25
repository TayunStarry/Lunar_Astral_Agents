package console

// draw_task.go 把原生图像采样的 step/total 桥接到统一进度表。
//
// 绘图引擎只回调「当前第几步 / 共几步」，没有任务开始与结束的通知；
// 这里用「步数回退或距上次上报过久」判定新任务，最后一步即视为完成。
// 这样运行状态的「创作进度」与音乐 / 演绎 / 观影是同一条呈现，不再只写系统日志。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
)

var drawTaskState struct {
	mu     sync.Mutex
	last   int
	at     time.Time
	active bool
}

// drawingParentActive 报告当前是否处于分镜 / 演奏这类上层创作状态。
// 静默逐镜绘制不能覆盖它们；但音乐批次已收尾、只剩补画镜头时，必须让人物显示绘画中。
func drawingParentActive() bool {
	switch agentstatus.Current() {
	case agentstatus.Storyboard, agentstatus.Music:
		return true
	default:
		return false
	}
}

func noteDrawProgress(step, total int) {
	if total <= 0 {
		return
	}
	state := &drawTaskState
	state.mu.Lock()
	defer state.mu.Unlock()

	if !state.active || step <= 1 || step < state.last || time.Since(state.at) > 2*time.Minute {
		taskprogress.Begin("draw", "图像绘制")
		state.active = true
		state.last = 0
	}
	state.last = step
	state.at = time.Now()
	// 静默绘制（演绎 / MV 分镜）同样会走到这里。非对话绘制没有 Painter 的
	// Drawing 上报，若这里不补，人物会在实际采样时停在待机或上一个状态。
	// 每步都补一次：上层状态（分镜 / 演奏）先结束后，后续采样仍能切到绘画中。
	if !drawingParentActive() {
		agentstatus.Touch(agentstatus.Drawing)
	}
	taskprogress.Report("draw", "draw", step, total)
	if step >= total {
		taskprogress.End("draw")
		state.active = false
	}
}
