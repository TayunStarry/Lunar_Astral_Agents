package life

// registry.go 生活体系的依赖注入点（由装配层显式接线，不在 init 里改全局状态）。

import (
	"context"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// SetWishHooks 注入愿望判定能力（由 lunar 包提供，避免包循环依赖）。
func SetWishHooks(due func() int, upcoming func(time.Time, time.Duration) string) {
	mu.Lock()
	defer mu.Unlock()
	if due != nil {
		wishDueHook = due
	}
	if upcoming != nil {
		wishUpcomingHook = upcoming
	}
}

// SetDialogueRoundsProvider 注入各角色最近若干轮对话读取能力（由 lunar 包提供）。
func SetDialogueRoundsProvider(provider func() []wishchain.Round) {
	mu.Lock()
	defer mu.Unlock()
	dialogueRoundsHook = provider
}

// SetPlanHooks 注入规划智能体与规划推送出口。
//
// emit 以 sender 人格名义把规划正文推入未读队列，并把路由指向 addressed 人格。
func SetPlanHooks(
	planner func(context.Context, PlanRequest) (Plan, error),
	emit func(sender, addressed, text string),
) {
	mu.Lock()
	defer mu.Unlock()
	if planner != nil {
		plannerHook = planner
	}
	if emit != nil {
		emitPlanHook = emit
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

// SetPersonaVoice 注入人格设定的读取入口：规划正文直接按该人格的系统提示词说话，
// 不在生活侧另写一份语气规则。
func SetPersonaVoice(provider func(persona string) string) {
	mu.Lock()
	defer mu.Unlock()
	if provider != nil {
		personaVoiceHook = provider
	}
}

// SetBiliHook 注入 B 站消息投递出口：把一条待处理消息变成对话者的未读消息。
func SetBiliHook(enqueue func(BiliMessage) bool) {
	mu.Lock()
	defer mu.Unlock()
	if enqueue != nil {
		biliEnqueueHook = enqueue
	}
}
