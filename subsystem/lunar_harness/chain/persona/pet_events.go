package persona

// pet_events.go 桌宠触发的三类运行时事件：时间提醒、点击互动与用户投喂。
//
// 它们不是琉璃人格的发言，也不是用户输入的文字消息：系统只是把「此刻该关心
// 一下用户 / 用户隔着桌宠摸了摸月华 / 用户投喂了月华某种食物」作为运行时上下文
// 交给月华，由月华直接与用户对话（ContextOnly：不广播、不归档、不写记忆）。
//
// 点击互动要求一轮应答只触发一次：入队时占用名额，月华完成本轮回应后释放；
// 月华回应前重复点击会被直接忽略，不会二次入队。投喂是一次实际消费了库存的
// 独立事件，不复用点击互动的一轮一次闸门，避免被同期点击吞掉。

import (
	"sync/atomic"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/userconfig"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// isPetDirectSource 判断来源是否为月华直接面向用户的桌面运行时事件。
func isPetDirectSource(source string) bool {
	return source == petReminderSource || source == petInteractionSource || source == petFeedingSource
}

// splitPetDirectMessages 把桌宠触发的运行时事件从批次中拆出：
// 它们必须单独由月华处理，不能被同批 @琉璃 的真实消息带去琉璃回合。
func splitPetDirectMessages(messages []PostMessage) (pets []PostMessage, rest []PostMessage) {
	for _, message := range messages {
		if isPetDirectSource(message.Source) {
			pets = append(pets, message)
		} else {
			rest = append(rest, message)
		}
	}
	return pets, rest
}

// hasPetInteractionMessage 本批消息是否包含点击互动。
func hasPetInteractionMessage(messages []PostMessage) bool {
	for _, message := range messages {
		if message.Source == petInteractionSource {
			return true
		}
	}
	return false
}

// petInteractionPending 点击互动等待月华回应：入队成功时置位，
// 月华完成这一轮应答后清除；期间到达的点击不会再次入队。
var petInteractionPending atomic.Bool

// currentUserName 当前真实用户的显示名。
func currentUserName() string {
	return textutil.NormalizeUserName(userconfig.ProfileName())
}

// petInteractionGate 尝试占用点击互动名额；已有一轮待回应时返回 false。
func petInteractionGate() bool {
	return petInteractionPending.CompareAndSwap(false, true)
}

// finishPetInteraction 月华已对本轮点击互动做出回应，释放名额。
func finishPetInteraction() {
	petInteractionPending.Store(false)
}

// logDroppedPetInteraction 记录被一轮一次闸门挡下的重复点击。
func logDroppedPetInteraction() {
	logger.Info(lunarCoreModule, "[桌面互动] 月华尚未回应上一轮点击互动，本次点击不再触发")
}
