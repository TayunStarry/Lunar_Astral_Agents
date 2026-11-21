package thinking

// wish_bridge.go 心愿链路与生活体系的桥接：愿望到期入未读队列、未来窗口摘要注入。
//
// 愿望存储、心情与态度统一收敛在 engine/wishchain；这里只负责把到期提醒
// 翻译成对话者运行时消息，以及提供未来窗口摘要。

import (
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// initWishes 初始化心愿链路（启动时调用）。
func initWishes() {
	wishchain.Load()
	logger.Info(lunarCoreModule, "[愿望] 初始化完成，待实现 %d 条", wishchain.CountPending())
}

// pushDueWishItems 消费到期愿望并以琉璃的名义写入未读队列，返回入队条数。
//
// 正文自带 `[用户: 琉璃]: ` 前缀、记录 Sender 为琉璃：前端按普通消息展示，
// 月华下一轮在上下文里收到「XX愿望到期」提醒，不需要任何隐藏逻辑。
// 前缀生成复用 agents/Crystal 的唯一实现，链不另写拼接。
func pushDueWishItems() int {
	notices := wishchain.ConsumeDue(time.Now())
	for _, notice := range notices {
		EnqueueMessage(PostMessage{
			Role:    RoleUser,
			Content: Crystal.WithSpeakerPrefix(dueWishMessage(notice)),
		})
	}
	if len(notices) > 0 {
		logger.Info(lunarCoreModule, "[愿望] 生活体系以琉璃名义推送 %d 条到期愿望", len(notices))
	}
	return len(notices)
}

// upcomingWishSummary 未来 window 内即将到期的愿望摘要；没有则返回空串。
func upcomingWishSummary(now time.Time, window time.Duration) string {
	return upcomingWishText(now, window)
}

// normalizeTime 兼容旧的时间归一化入口（测试与外部小工具使用）。
func normalizeTime(raw string) string {
	return wishchain.NormalizeTime(raw)
}
