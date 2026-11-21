package thinking

// tick_runtime.go 月华接入引擎 Tick 运行时的声明层。
//
// 调度规则（忙让出、特许响应、强制事件抢占、优先级排序、空闲冷却与状态持久化）
// 全部由 chain/thinking/tickloop 提供；本文件只声明月华的快照来源与宿主钩子。

import (
	"time"

	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/chain/thinking/tickloop"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/tickpermit"
)

// newTickScheduler 创建月华 Tick 调度器并恢复上次持久化状态。
func newTickScheduler() *tickScheduler {
	return tickloop.New(tickloop.Hooks[TickSnapshot]{
		Module:        tickModule,
		StateFile:     tickStateFile,
		PersistEveryN: tickPersistEveryN,
		Snapshot: func(idleTicks int) TickSnapshot {
			return TickSnapshot{
				Now:       time.Now(),
				IdleTicks: idleTicks,
				Unread:    UnreadCount(),
			}
		},
		Permit:                 tickpermit.Default(),
		AllowResponseWhileBusy: true,
		Forced:                 life.HasPendingEvent,
		NotifyIdle:             func() { notifyIdleHook() },
		IdleThreshold:          life.IdleThreshold,
		OnError: func(systemID string, err error) {
			logTickError(systemID, err)
		},
	})
}

// logTickError 记录 Tick 调度失败（只记日志，不再进入故障处理队列）。
func logTickError(systemID string, err error) {
	if err == nil {
		return
	}
	logger.Warn(tickModule, "Tick 调度失败（%s）: %v", systemID, err)
}
