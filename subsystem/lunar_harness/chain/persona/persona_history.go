package persona

// persona_history.go 双人格共享的唯一历史与唯一远期记忆。
//
// 月华与琉璃不是两份上下文：历史数组只有一份（dialogueRole.Messages），
// 远期记忆每轮只检索一次，两个智能体读同一个字符串。两个人格各自持有系统提示词、
// 工具清单与引擎快照（标识 dialogue / crystal），但历史只用这一份：
// 人格发言在写入前就清洗正文并补好 `[用户: 名字]: ` 前缀，装配提示词时统一按
// user 回放，只有最新一条应答保留 assistant（见 model.go 的 dialogMessage）。
// 任何人格都不允许自建历史数组、复制历史或另写一套淘汰策略；
// 淘汰只有一种：上限 56 条、触顶一次移出最早的 28 条（见 writeContext）。

import (
	"strings"
)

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

// applySharedRag 检索本轮远期记忆并交给两个智能体共用。
//
// 唯一检索实现：月华与琉璃读同一段文本，不存在第二份 RAG。
// 没有可渲染内容时整段不出现（不留空标题）。
func applySharedRag(userMessages []string) {
	if dialogueRole == nil {
		return
	}
	text := ""
	if memorizerRole != nil && len(userMessages) > 0 {
		text = strings.TrimSpace(memorizerRole.queryRagTemplate(userMessages))
	}
	sharedRagText = text
	if text == "" {
		dialogueRole.RagMessages = nil
		return
	}
	dialogueRole.RagMessages = []PostMessage{{Role: RoleUser, Content: text}}
}

// currentRagText 本轮远期记忆文本：两个智能体读的是同一个字符串。
func currentRagText() string {
	return sharedRagText
}
