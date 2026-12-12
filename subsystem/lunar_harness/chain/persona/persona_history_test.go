package persona

// persona_history_test.go 双人格共享的唯一历史：同一个数组、同一个 assistant 角色、
// 同一份 128 条 / 80 条批量淘汰策略；任何人格都不另立数组，也不搬运历史。

import (
	"fmt"
	"testing"
)

// withSharedHistory 用临时对话者实例替换全局实例，测试结束恢复。
func withSharedHistory(t *testing.T) *DialogueRole {
	t.Helper()
	previous := dialogueRole
	dialogueRole = &DialogueRole{ModelBuilder: &ModelBuilder{ContextLimit: maxCacheMessages, ArchiveDiscarded: true}}
	t.Cleanup(func() { dialogueRole = previous })
	return dialogueRole
}

// withCachedMessages 用临时记录替换全局缓存，测试结束恢复。
func withCachedMessages(t *testing.T, records []CachedMessage) {
	t.Helper()
	cacheMu.Lock()
	previous := cachedMessages
	cachedMessages = records
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = previous
		cacheMu.Unlock()
	})
}

// 两个人格的发言都写进同一个数组，写入时角色一律是 assistant（装配时再统一成 user），
// 正文写入前就已带好各自的 `[用户: 名字]: ` 前缀。
func TestSharedHistoryKeepsBothPersonasAsAssistant(t *testing.T) {
	role := withSharedHistory(t)
	appendHistory(PostMessage{Role: RoleUser, Content: "[用户: 钛宇]: 早上好"})
	appendHistory(PostMessage{Role: RoleAssistant, Content: "[用户: 琉璃]: 姐姐在忙，我先陪你"})
	appendHistory(PostMessage{Role: RoleAssistant, Content: "[用户: 月华]: 我在呢"})

	if len(role.Messages) != 3 {
		t.Fatalf("应写入 3 条共享历史，实得 %d 条", len(role.Messages))
	}
	for index, want := range []string{RoleUser, RoleAssistant, RoleAssistant} {
		if role.Messages[index].Role != want {
			t.Fatalf("第 %d 条角色应为 %s，实得 %s", index, want, role.Messages[index].Role)
		}
	}
}

// 历史触顶一次性淘汰最早的 80 条：128 条上限、触顶后保留最新 48 条。
func TestSharedHistoryTrimsEarliestBatch(t *testing.T) {
	role := withSharedHistory(t)
	for i := 0; i < maxCacheMessages; i++ {
		appendHistory(PostMessage{Role: RoleAssistant, Content: fmt.Sprintf("第 %d 条", i)})
	}
	appendHistory(PostMessage{Role: RoleAssistant, Content: fmt.Sprintf("第 %d 条", maxCacheMessages)})

	wantLen := maxCacheMessages - recentArchiveBatch + 1
	if len(role.Messages) != wantLen {
		t.Fatalf("触顶后应剩 %d 条，实得 %d 条", wantLen, len(role.Messages))
	}
	if want := fmt.Sprintf("第 %d 条", recentArchiveBatch); role.Messages[0].Content != want {
		t.Fatalf("应淘汰最早的 %d 条，首条应为 %q，实得 %q", recentArchiveBatch, want, role.Messages[0].Content)
	}
}
