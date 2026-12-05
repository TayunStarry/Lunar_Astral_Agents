package life

// wish.go 愿望判定：只在生活体系运行时调用。
//
// 到期提醒入未读队列、心情结算都由 lunar 包通过 SetWishHooks 注入，
// 避免 chain/life 反向依赖具体的持久化实现。

// JudgeWishes 把到期愿望以琉璃名义写入未读队列。
func JudgeWishes() {
	mu.Lock()
	dueHook := wishDueHook
	mu.Unlock()
	if dueHook != nil {
		dueHook()
	}
}
