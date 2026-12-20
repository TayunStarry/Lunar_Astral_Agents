package persona

// wish_bridge.go 心愿链路与生活体系的桥接：愿望到期入未读队列。
//
// 愿望存储、心情与态度统一收敛在 engine/wishchain；这里只负责把到期提醒
// 翻译成对话者运行时消息。

import (
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// initWishes 初始化心愿链路（启动时调用）。
func initWishes() {
	wishchain.Load()
	logger.Info(lunarCoreModule, "[愿望] 初始化完成，待实现 %d 条", wishchain.CountPending())
}

// pushDueWishItems 消费到期愿望并以琉璃的名义写入未读队列，返回入队条数。
//
// 与桌面提醒 / 摸摸头互动一致：正文仍是琉璃口吻的「XX愿望到期」，但来源标记为
// 内部调度（wish_due），只进入月华本轮模型上下文，不写近期记忆、不广播前端，
// 由月华自然地对这份来自琉璃的提醒做出反应。
func pushDueWishItems() int {
	notices := wishchain.ConsumeDue(time.Now())
	for _, notice := range notices {
		EnqueueMessage(PostMessage{
			Role:    RoleUser,
			Content: Crystal.WithSpeakerPrefix(dueWishMessage(notice)),
			Source:  wishDueSource,
			Persona: PersonaLunar,
		})
	}
	if len(notices) > 0 {
		logger.Info(lunarCoreModule, "[愿望] 生活体系以琉璃名义推送 %d 条到期愿望", len(notices))
	}
	return len(notices)
}

// normalizeTime 时间归一化入口（测试与外部小工具使用）。
func normalizeTime(raw string) string {
	return wishchain.NormalizeTime(raw)
}
