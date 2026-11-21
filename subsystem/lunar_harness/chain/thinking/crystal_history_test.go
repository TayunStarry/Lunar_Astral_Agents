package thinking

// crystal_history_test.go 琉璃上下文的来源与截断规则：
// 统一聊天记录最新 48 条，按条数截断；角色按说话人归属，不按字符切分。

import (
	"fmt"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Crystal"
)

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

func TestCrystalHistoryTakesLatestByCount(t *testing.T) {
	records := make([]CachedMessage, 0, 70)
	for i := range 70 {
		records = append(records, CachedMessage{
			ID:      fmt.Sprintf("m-%d", i),
			Role:    RoleUser,
			Content: fmt.Sprintf("第 %d 条", i),
		})
	}
	withCachedMessages(t, records)

	messages := crystalHistoryMessages(maxCacheMessages, "")
	if len(messages) != maxCacheMessages {
		t.Fatalf("应取 %d 条，实际 %d", maxCacheMessages, len(messages))
	}
	if messages[0].Content != "第 22 条" {
		t.Fatalf("应取最新的 %d 条（从第 22 条开始），实际首条: %q", maxCacheMessages, messages[0].Content)
	}
	if messages[len(messages)-1].Content != "第 69 条" {
		t.Fatalf("末条应是最新消息，实际: %q", messages[len(messages)-1].Content)
	}
}

func TestCrystalHistoryRoleMapping(t *testing.T) {
	withCachedMessages(t, []CachedMessage{
		{Role: RoleUser, Content: "早上好", Sender: "钛宇"},
		{Role: RoleAssistant, Content: "姐姐在忙，我先陪你", Sender: ""},
		{Role: RoleAssistant, Content: "[用户: 琉璃]: 我在呢", Sender: Crystal.SpeakerName},
		{Role: RoleTool, Content: "工具输出不应进入历史"},
		{Role: RoleUser, Categories: []string{"image"}},
	})

	messages := crystalHistoryMessages(maxCacheMessages, "")
	if len(messages) != 4 {
		t.Fatalf("工具记录应被跳过，附件记录应保留占位，实际条数 %d", len(messages))
	}
	if messages[0].Role != "user" || messages[0].Content != "[用户: 钛宇]: 早上好" {
		t.Fatalf("用户发言应补说话人前缀，实际: %+v", messages[0])
	}
	if messages[1].Role != "user" || messages[1].Content != "[用户: 月华]: 姐姐在忙，我先陪你" {
		t.Fatalf("月华发言应归到用户侧，实际: %+v", messages[1])
	}
	if messages[2].Role != "assistant" || messages[2].Content != "我在呢" {
		t.Fatalf("琉璃自己的发言应为 assistant 且去掉前缀，实际: %+v", messages[2])
	}
	if messages[3].Role != "user" || messages[3].Content != "[图片]" {
		t.Fatalf("只有附件的消息应保留占位，实际: %+v", messages[3])
	}
}

func TestCrystalHistorySkipsCurrentInstruction(t *testing.T) {
	withCachedMessages(t, []CachedMessage{
		{Role: RoleUser, Content: "[用户: 钛宇]: 之前的话"},
		{Role: RoleUser, Content: "[用户: 钛宇]: @琉璃 帮我看看配置"},
	})
	messages := crystalHistoryMessages(maxCacheMessages, "[用户: 钛宇]: @琉璃 帮我看看配置")
	if len(messages) != 1 || messages[0].Content != "[用户: 钛宇]: 之前的话" {
		t.Fatalf("当前指令不应在历史里重复出现，实际: %+v", messages)
	}
}

func TestCrystalHistoryStopsAtLimit(t *testing.T) {
	withCachedMessages(t, []CachedMessage{
		{Role: RoleUser, Content: "一"},
		{Role: RoleUser, Content: "二"},
	})
	messages := crystalHistoryMessages(1, "")
	if len(messages) != 1 || messages[0].Content != "二" {
		t.Fatalf("limit 应只保留最新一条，实际: %+v", messages)
	}
}
