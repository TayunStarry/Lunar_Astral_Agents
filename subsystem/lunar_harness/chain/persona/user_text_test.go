package persona

import "testing"

func TestSplitUserPrefixHandlesGroupPrefix(t *testing.T) {
	cases := []struct {
		text   string
		sender string
		body   string
	}{
		{"[用户: 钛宇星光阁]: 你好", "钛宇星光阁", "你好"},
		{"[群聊: 『 星月智能 』][用户: 月白清风]: 瞳瞳现在也就只能整整日语了", "月白清风", "瞳瞳现在也就只能整整日语了"},
		{"没有前缀的一句话", "", "没有前缀的一句话"},
	}
	for _, c := range cases {
		sender, body := splitUserPrefix(c.text)
		if sender != c.sender || body != c.body {
			t.Fatalf("拆分 %q 得到 (%q, %q)，期望 (%q, %q)", c.text, sender, body, c.sender, c.body)
		}
	}
}

func TestRecentAffectionRoundsPerRoleWindow(t *testing.T) {
	cacheMu.Lock()
	saved := cachedMessages
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cachedMessages = saved
		cacheMu.Unlock()
	})

	records := []CachedMessage{
		{ID: "u1", Role: RoleUser, Content: "[群聊: 星月小屋][用户: 月白清风]: 你好"},
		{ID: "r1", Role: RoleAssistant, Content: "月白你好呀"},
	}
	for i := 0; i < 7; i++ {
		records = append(records,
			CachedMessage{ID: "u" + string(rune('a'+i)), Role: RoleUser, Content: "[用户: 钛宇星光阁]: 第" + string(rune('0'+i)) + "句话"},
			CachedMessage{ID: "r" + string(rune('a'+i)), Role: RoleAssistant, Content: "回应" + string(rune('0'+i))},
		)
	}
	// 没有回应的发言不构成成对交互
	records = append(records, CachedMessage{ID: "u-last", Role: RoleUser, Content: "[用户: 钛宇星光阁]: 还没回我"})

	cacheMu.Lock()
	cachedMessages = records
	cacheMu.Unlock()

	rounds := recentAffectionRounds()
	if len(rounds) != 1+affectionRoundWindow {
		t.Fatalf("应取月白 1 轮 + 钛宇 5 轮，实际 %d 轮", len(rounds))
	}
	if rounds[0].UserName != "月白清风" || rounds[0].ReplyText != "月白你好呀" {
		t.Fatalf("首轮应为月白清风，实际 %+v", rounds[0])
	}
	newest := rounds[len(rounds)-1]
	if newest.UserName != "钛宇星光阁" || newest.UserText != "第6句话" || newest.ReplyText != "回应6" {
		t.Fatalf("最新一轮应为第6句话，实际 %+v", newest)
	}
}

// TestRecentAffectionRoundsTagPersona 回应按人格归属：琉璃的回应记在琉璃名下，
// 以她名义推送的愿望提醒不构成用户发言。
func TestRecentAffectionRoundsTagPersona(t *testing.T) {
	records := []CachedMessage{
		{ID: "u1", Role: RoleUser, Content: "[用户: 月白清风]: 今天好累"},
		{ID: "r1", Role: RoleAssistant, Content: "辛苦啦，早点休息"},
		// 用户点名琉璃：这轮回应属于琉璃自己的心情
		{ID: "u2", Role: RoleUser, Content: "[用户: 月白清风]: 琉璃你在吗"},
		{ID: "c1", Role: RoleAssistant, Sender: "琉璃", Content: "[用户: 琉璃]: 我在的"},
		// 愿望到期提醒以琉璃名义入队，任何人格对它的回应都不能配给更早的真实发言
		{ID: "w1", Role: RoleUser, Content: "[用户: 琉璃]: 学吉他愿望到期"},
		{ID: "r2", Role: RoleAssistant, Content: "嗯，我去看看愿望"},
	}
	withCachedMessages(t, records)

	rounds := recentAffectionRounds()
	if len(rounds) != 2 {
		t.Fatalf("应有 2 轮真实用户配对，实际 %d 轮: %+v", len(rounds), rounds)
	}
	if got := rounds[0]; got.UserName != "月白清风" || got.UserText != "今天好累" || got.Persona != PersonaLunar {
		t.Fatalf("首轮应为月华的配对: %+v", got)
	}
	if got := rounds[1]; got.UserText != "琉璃你在吗" || got.Persona != PersonaCrystal {
		t.Fatalf("次轮应归到琉璃名下: %+v", got)
	}
}

// TestWishNoticeIsNotUserUtterance 愿望提醒既不进情感配对，也不被记成最新用户发言。
func TestWishNoticeIsNotUserUtterance(t *testing.T) {
	lastUserTextMu.Lock()
	saved := lastUserText
	lastUserText = ""
	lastUserTextMu.Unlock()
	t.Cleanup(func() {
		lastUserTextMu.Lock()
		lastUserText = saved
		lastUserTextMu.Unlock()
	})
	withCachedMessages(t, []CachedMessage{
		{ID: "w1", Role: RoleUser, Content: "[用户: 琉璃]: 学吉他愿望到期"},
		{ID: "r1", Role: RoleAssistant, Content: "嗯，我去看看愿望"},
	})

	if rounds := recentAffectionRounds(); len(rounds) != 0 {
		t.Fatalf("提醒不构成用户发言，不应产生情感轮次: %+v", rounds)
	}
	rememberUserUtterance("[用户: 琉璃]: 学吉他愿望到期")
	if got := latestUserUtterance(); got != "" {
		t.Fatalf("提醒不应被记成最新用户发言，实际 %q", got)
	}
}
