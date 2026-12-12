package persona

// persona_history.go 双人格共享的唯一历史。
//
// 月华与琉璃不是两份上下文：历史数组只有一份（dialogueRole.Messages）。
// 两个人格各自持有系统提示词、工具清单与引擎快照（标识 lunar / crystal），
// 但历史只用这一份：人格发言始终以 assistant 角色写入，正文带 `[用户: 名字]: `
// 前缀区分是谁；任何人格都不允许自建历史数组、复制历史或另写一套淘汰策略。
// 淘汰只有一种：上限 128 条、触顶一次移出最早的 80 条（见 writeContext）。

// appendHistory 唯一写入入口：本回合消息与两个人格的终稿都写同一个数组。
func appendHistory(message PostMessage) {
	if dialogueRole == nil {
		return
	}
	dialogueRole.writeContext(message)
}

// drainTurnContextToHistory 把本回合缓冲写进唯一历史数组并清空缓冲。
//
// 回合开始时统一写入，不看本轮由谁推理：历史不存在「谁回答就由谁搬运」的分支。
func drainTurnContextToHistory() {
	unreadMu.Lock()
	pending := append([]PostMessage(nil), turnContext...)
	turnContext = nil
	unreadMu.Unlock()
	for _, message := range pending {
		appendHistory(message)
	}
}
