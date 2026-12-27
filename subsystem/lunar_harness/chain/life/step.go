package life

// step.go 一次生活 Tick：固定维护 + 日记任务 + 生活事件步骤 / 空闲唤醒。
//
// 生活系统不生成聊天正文：它决定何时推进生活事件步骤（随机开场人格与固定 6 轮对话额度）、
// 何时把已完成事件的纲要交给随机选定的人格写日记，以及无事件时叫醒哪个人格。
// 具体的对话与工具调用都发生在人格回合里。

import (
	"context"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// Step 由 Tick 调度器调用：执行固定维护，推进日记 / 生活事件或空闲唤醒。
func Step(ctx context.Context) error {
	flushEventState()
	for _, failure := range runFixedSteps(ctx) {
		logger.Warn(Module, "[生活] 维护步骤未完成: %v", failure)
	}

	now := time.Now()

	// 已完成事件的日记优先：只把事件纲要作为临时运行时消息交给随机选定的人格。
	if task, ok := PendingDiaryTask(); ok {
		mu.Lock()
		diary := diaryHook
		mu.Unlock()
		if diary != nil && diary(task.Persona, task.Outline) {
			CompleteDiaryTask(task.Persona)
			logger.Info(Module, "[生活] 已完成事件「%s」的日记任务交给 %s", diaryDayLabel(task), speakerOf(task.Persona))
			return nil
		}
		if diary != nil {
			FailDiaryTask(task.Persona)
			logger.Warn(Module, "[生活] 日记任务入队失败（%s）", speakerOf(task.Persona))
		}
	}

	// 生活事件：检查上一轮事件状态，未完成继续推进，完成则设计新事件。
	if turn := NextEventTurn(ctx, now); turn != nil {
		mu.Lock()
		turnHook := eventTurnHook
		mu.Unlock()
		if turnHook == nil {
			logger.Warn(Module, "[生活] 生活事件回合钩子未注入，本次未触发")
			return nil
		}
		turnHook(turn.Opener, turn.Bubble, turn.Content, turn.Rounds)
		logger.Info(Module, "[生活] 生活事件步骤触发：%s", EventSummary(*turn))
		return nil
	}

	persona := nextIdlePersona()
	markWoke(now, persona)
	mu.Lock()
	wake := idleHook
	mu.Unlock()
	if wake == nil {
		logger.Warn(Module, "[生活] 空闲唤醒钩子未注入，本次未唤醒人格")
		return nil
	}
	wake(persona)
	logger.Info(Module, "[生活] 空闲唤醒 %s", speakerOf(persona))
	return nil
}

func diaryDayLabel(task DiaryTask) string {
	if task.Day != "" {
		return task.Day
	}
	return task.Outline
}
