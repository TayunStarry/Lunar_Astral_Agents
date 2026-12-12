package life

// step.go 一次生活 Tick：固定维护 + 空闲唤醒。
//
// 生活系统不生成聊天内容，也不执行业务动作：它只在长时间空闲时叫醒一个人格，
// 由该人格在自己的回合里按人设与心情决定做什么、和对方说什么、用哪个工具。
// 下一轮叫醒另一个人格，保证双方都有发起对话的机会。

import (
	"context"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// Step 由 Tick 调度器调用：执行固定维护，然后唤醒一个人格。
func Step(ctx context.Context) error {
	// 事件状态在人格回合里只改内存；到这里统一落盘，避免把磁盘写入塞进回复路径。
	flushEventState()

	for _, failure := range runFixedSteps(ctx) {
		logger.Warn(Module, "[生活] 维护步骤未完成: %v", failure)
	}
	now := time.Now()
	JudgeWishes()

	// B 站消息拉取属于生活职责：先把消息中心灌进待投递队列，逐条投递由 Tick 负责。
	PullBiliMessages(ctx)
	FlushBiliReplies()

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
