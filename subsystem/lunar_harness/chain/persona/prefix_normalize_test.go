package persona

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestPersonaReplyBodyStripsModelSpeakerLabels(t *testing.T) {
	cases := []struct {
		persona string
		in      string
		want    string
	}{
		{PersonaLunar, "[用户: 月华]: [月华]: 留一半吧——那半截矮坎，其实是我小时候最偏爱的那种。", "留一半吧——那半截矮坎，其实是我小时候最偏爱的那种。"},
		{PersonaLunar, "[月华]: 留一半吧", "留一半吧"},
		{PersonaLunar, "[月华]：留一半吧", "留一半吧"},
		{PersonaLunar, "[月华] 留一半吧", "留一半吧"},
		{PersonaLunar, "[用户: 月华] 留一半吧", "留一半吧"},
		{PersonaLunar, "月华：留一半吧", "留一半吧"},
		{PersonaLunar, "留一半吧", "留一半吧"},
		{PersonaLunar, "[月华](https://example.com) 你好", "[月华](https://example.com) 你好"},
		{PersonaCrystal, "[用户: 琉璃]: [琉璃]: 我在的", "我在的"},
		{PersonaCrystal, "琉璃：我在的", "我在的"},
	}
	for _, c := range cases {
		if got := personaReplyBody(c.persona, c.in); got != c.want {
			t.Errorf("personaReplyBody(%q, %q) = %q, want %q", c.persona, c.in, got, c.want)
		}
	}
}

func TestHistoryReplyStripsSelfSpeakerLabelBeforePrefix(t *testing.T) {
	lunar := historyReply(PersonaLunar, "[月华]: 留一半吧")
	if lunar.Content != "[用户: 月华]: 留一半吧" {
		t.Fatalf("月华历史记录 = %q", lunar.Content)
	}
	crystal := historyReply(PersonaCrystal, "[琉璃]: 我在的")
	if crystal.Content != "[用户: 琉璃]: 我在的" {
		t.Fatalf("琉璃历史记录 = %q", crystal.Content)
	}
}

func TestNormalizeRecordCleansLegacySpeakerLabels(t *testing.T) {
	legacy := normalizeRecord(map[string]any{
		"id":        "legacy-1",
		"role":      RoleAssistant,
		"content":   "[用户: 月华]: [月华]: 留一半吧——那半截矮坎，其实是我小时候最偏爱的那种。",
		"timestamp": float64(1797915751344),
	})
	if legacy == nil || legacy.Content != "[用户: 月华]: 留一半吧——那半截矮坎，其实是我小时候最偏爱的那种。" || legacy.Sender != "月华" {
		t.Fatalf("旧助手记录清洗异常: %+v", legacy)
	}

	crystal := normalizeRecord(map[string]any{
		"id":      "legacy-2",
		"role":    RoleAssistant,
		"sender":  "琉璃",
		"content": "[用户: 琉璃]: [琉璃]: 我在的",
	})
	if crystal == nil || crystal.Content != "[用户: 琉璃]: 我在的" || crystal.Sender != "琉璃" {
		t.Fatalf("旧琉璃记录清洗异常: %+v", crystal)
	}

	card := normalizeRecord(map[string]any{
		"id":      "card-1",
		"role":    RoleAssistant,
		"content": "@V.007",
	})
	if card == nil || card.Content != "@V.007" {
		t.Fatalf("资源卡片记录不应被改写: %+v", card)
	}

	missing := normalizeRecord(map[string]any{"role": RoleUser, "content": "没有前缀的发言"})
	if missing == nil || missing.Content != "[用户: 子幽]: 没有前缀的发言" || missing.Sender != "子幽" {
		t.Fatalf("缺失用户名的记录应回落默认用户: %+v", missing)
	}

	invalid := normalizeRecord(map[string]any{"role": RoleUser, "sender": "坏]名", "content": "[用户: 坏]名]: 你好"})
	if invalid == nil || invalid.Content != "[用户: 子幽]: 你好" || invalid.Sender != "子幽" {
		t.Fatalf("非法用户名记录应回落默认用户: %+v", invalid)
	}
}

func TestEventBubbleCacheRoundTripWithoutSpeaker(t *testing.T) {
	content := "生活片段 · 整理旧箱子\n第 1/4 步 · 开始 · 书房 · 10:00\n翻出一件旧物"
	record := normalizeRecord(map[string]any{
		"id":        "event-1",
		"role":      RoleEvent,
		"content":   content,
		"timestamp": float64(1797915751344),
	})
	if record == nil || record.Role != RoleEvent || record.Content != content || record.Sender != "" {
		t.Fatalf("事件气泡记录异常: %+v", record)
	}
	if len(record.Categories) != 1 || record.Categories[0] != "life_event" {
		t.Fatalf("事件气泡分类异常: %+v", record.Categories)
	}
	contextMsg := cachedToContext(*record)
	if contextMsg == nil || contextMsg.Role != RoleUser || contextMsg.ContextOnly || contextMsg.Content != content {
		t.Fatalf("事件气泡还原上下文异常: %+v", contextMsg)
	}
	if strings.Contains(contextMsg.Content.(string), "[用户:") {
		t.Fatalf("事件气泡不应带用户名前缀: %q", contextMsg.Content)
	}
}

func TestPushLifeEventBubbleCachesAndPushes(t *testing.T) {
	setupEnqueueTest(t)
	var pushedType string
	var pushedData PushContextData
	PushMessageFunc = func(msgType string, data any) {
		pushedType = msgType
		pushedData, _ = data.(PushContextData)
	}
	content := "生活片段 · 测试事件\n第 1/4 步 · 开始 · 书房 · 10:00"
	id := pushLifeEventBubble(content)
	if id == "" {
		t.Fatal("场景气泡应返回稳定消息 ID")
	}
	if pushedType != "context" || pushedData.Type != "life_event" || pushedData.ID != id || pushedData.Content != content {
		t.Fatalf("场景气泡推送数据异常: type=%q data=%+v", pushedType, pushedData)
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cachedMessages) != 1 {
		t.Fatalf("场景气泡应写入一条对话缓存，实际 %d 条", len(cachedMessages))
	}
	record := cachedMessages[0]
	if record.ID != id || record.Role != RoleEvent || record.Content != content || len(record.Categories) == 0 || record.Categories[0] != "life_event" {
		t.Fatalf("场景气泡缓存记录异常: %+v", record)
	}
}

func setupEnqueueTest(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	unreadMu.Lock()
	savedUnread := unreadContext
	savedTurn := turnContext
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	cacheMu.Lock()
	savedCache := cachedMessages
	cachedMessages = nil
	cacheMu.Unlock()
	previousPush := PushMessageFunc
	PushMessageFunc = func(string, any) {}
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = savedUnread
		turnContext = savedTurn
		unreadMu.Unlock()
		cacheMu.Lock()
		cachedMessages = savedCache
		cacheMu.Unlock()
		PushMessageFunc = previousPush
	})
}

func TestEnqueueMessageNormalizesUserIdentity(t *testing.T) {
	cases := []struct {
		name        string
		content     any
		wantContent string
		wantSender  string
	}{
		{"missing_prefix_gets_default", "@月华 你好", "[用户: 子幽]: @月华 你好", "子幽"},
		{"valid_prefix_kept", "[用户: 小明]: 在吗", "[用户: 小明]: 在吗", "小明"},
		{"invalid_bracket_name_falls_back", "[用户: 坏]名]: 你好", "[用户: 子幽]: 你好", "子幽"},
		{"invalid_colon_name_falls_back", "[用户: 坏:名]: 你好", "[用户: 子幽]: 你好", "子幽"},
		{"empty_name_falls_back", "[用户: ]: 你好", "[用户: 子幽]: 你好", "子幽"},
		{"group_prefix_preserved", "[群聊: 星月小屋][用户: 月白清风]: 你好", "[群聊: 星月小屋][用户: 月白清风]: 你好", "月白清风"},
		{"group_invalid_name_falls_back", "[群聊: 星月小屋][用户: 坏]名]: 你好", "[群聊: 星月小屋][用户: 子幽]: 你好", "子幽"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupEnqueueTest(t)
			EnqueueMessage(PostMessage{Role: RoleUser, Content: c.content})
			if len(unreadContext) != 1 {
				t.Fatalf("入队消息数 = %d", len(unreadContext))
			}
			got, _ := unreadContext[0].Content.(string)
			if got != c.wantContent {
				t.Fatalf("入队正文 = %q, want %q", got, c.wantContent)
			}
			cacheMu.Lock()
			defer cacheMu.Unlock()
			if len(cachedMessages) != 1 || cachedMessages[0].Sender != c.wantSender || cachedMessages[0].Content != c.wantContent {
				t.Fatalf("用户记录异常: %+v", cachedMessages)
			}
		})
	}
}

func TestEnqueueMessageNormalizesMediaOnlyContent(t *testing.T) {
	setupEnqueueTest(t)
	content := []map[string]any{
		{"type": "text", "text": "[群聊: 星月小屋][用户: 坏]名]: "},
		{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/a.jpg"}},
	}
	EnqueueMessage(PostMessage{Role: RoleUser, Content: content})
	items := asItems(unreadContext[0].Content)
	if len(items) != 2 || items[0].Type != ContentText || items[0].Text != "[群聊: 星月小屋][用户: 子幽]: " {
		t.Fatalf("数组消息前缀规整异常: %+v", items)
	}

	// 没有任何文本项的媒体消息也要补上默认用户前缀，避免发送者为空。
	setupEnqueueTest(t)
	audioOnly := []ContentItem{{Type: ContentImageURL, ImageURL: &URLPayload{URL: "https://example.com/a.jpg"}}}
	EnqueueMessage(PostMessage{Role: RoleUser, Content: audioOnly})
	items = asItems(unreadContext[0].Content)
	if len(items) != 2 || items[0].Type != ContentText || items[0].Text != "[用户: 子幽]: " {
		t.Fatalf("纯媒体消息应补默认用户前缀: %+v", items)
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cachedMessages) != 1 || cachedMessages[0].Sender != "子幽" {
		t.Fatalf("纯媒体用户记录发送者异常: %+v", cachedMessages)
	}
}

func TestEnqueueMessageKeepsInternalSourceUntouched(t *testing.T) {
	setupEnqueueTest(t)
	prompt := "## 时间提醒\n（这是系统此刻的提醒，不是对方发来的新消息：现在是午餐时间，用户还在电脑前。）"
	EnqueueMessage(PostMessage{Role: RoleUser, Source: petReminderSource, Content: prompt})
	if len(unreadContext) != 1 || !unreadContext[0].ContextOnly {
		t.Fatalf("内部调度消息应只进上下文: %+v", unreadContext)
	}
	if got, _ := unreadContext[0].Content.(string); got != prompt {
		t.Fatalf("内部调度消息不应被用户前缀规整改写: %q", got)
	}
	if strings.Contains(unreadContext[0].Content.(string), "[用户:") {
		t.Fatal("运行时提醒不应伪装成用户发言前缀")
	}
}
