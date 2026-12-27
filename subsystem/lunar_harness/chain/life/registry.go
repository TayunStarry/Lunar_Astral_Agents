package life

// registry.go 生活体系的依赖注入点（由装配层显式接线，不在 init 里改全局状态）。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// SetDialogueRoundsProvider 注入各角色最近若干轮对话读取能力（由 lunar 包提供）。
func SetDialogueRoundsProvider(provider func() []emotion.Round) {
	mu.Lock()
	defer mu.Unlock()
	dialogueRoundsHook = provider
}

// SetIdleHook 注入空闲唤醒出口：生活链只决定「叫谁醒来」，聊什么由人格自己决定。
func SetIdleHook(wake func(persona string)) {
	mu.Lock()
	defer mu.Unlock()
	if wake != nil {
		idleHook = wake
	}
}

// SetEventTurnHook 注入生活事件步骤出口：生活链只决定谁开场、聊几轮、给什么背景，
// 具体对话由人格回合完成。
func SetEventTurnHook(turn func(persona, bubble, beat string, rounds int)) {
	mu.Lock()
	defer mu.Unlock()
	if turn != nil {
		eventTurnHook = turn
	}
}

// SetDiaryHook 注入日记生成出口：返回 true 表示任务已交给对应人格。
func SetDiaryHook(diary func(persona, outline string) bool) {
	mu.Lock()
	defer mu.Unlock()
	if diary != nil {
		diaryHook = diary
	}
}

// SetTickInterval 注入 Tick 间隔，并按它把 15 分钟空闲换算成 Tick 数。
//
// 空闲阈值只在这一处换算：调度器改频率时，生活侧不需要再手改一份口径不同的常数。
func SetTickInterval(interval time.Duration) {
	if interval <= 0 {
		return
	}
	mu.Lock()
	tickInterval = interval
	idleThreshold = int(idleActivation / interval)
	threshold := idleThreshold
	mu.Unlock()
	logger.Info(Module, "[生活] 空闲阈值换算为 %d 个 Tick（间隔 %s，空闲 %s）",
		threshold, interval, idleActivation)
}
