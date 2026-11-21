package processor

import "YaraFlow/internal/clock"

// SetClock 把聊天侧接到统一时钟上。
//
// 必须在 StartEmotionDecay 之前调用；接上之后情绪回落由 clock 发 tick，
// 不再自己起 ticker。
func (bot *ChatBot) SetClock(hub *clock.Hub, d clock.Dispatcher) {
	if hub == nil || d == nil {
		return
	}
	bot.clockHub = hub
	bot.clockDispatcher = d
}

// SetClock 把群处理器接到统一时钟上。
// 必须在 StartCleanup 之前调用。
func (gp *GroupProcessor) SetClock(hub *clock.Hub, d clock.Dispatcher) {
	if hub == nil || d == nil {
		return
	}
	gp.clockHub = hub
	gp.clockDispatcher = d
}
