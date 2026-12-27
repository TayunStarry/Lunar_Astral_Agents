package persona

// resource_card_test.go 网络句柄卡片的服务端出口：
//   - 用户消息完成资源转换后，同一条记录从 BV / 链接更新为 @V / @U 句柄并重新广播；
//   - 月华观影成功后自动发出一条只含网络句柄的助手卡片消息，不改动状态与评论触发。

import (
	"slices"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func withCardTestLocalDir(t *testing.T) {
	t.Helper()
	orig := config.LocalDir
	config.LocalDir = t.TempDir()
	cacheMu.Lock()
	prevSnapshot := lastSnapshot
	lastSnapshot = ""
	cacheMu.Unlock()
	t.Cleanup(func() {
		config.LocalDir = orig
		cacheMu.Lock()
		lastSnapshot = prevSnapshot
		cacheMu.Unlock()
	})
}

func TestUpdateUserRecordReplacesConvertedContent(t *testing.T) {
	withCardTestLocalDir(t)
	withCachedMessages(t, []CachedMessage{{
		ID:          "m-card",
		Role:        RoleUser,
		Categories:  []string{"text", "voice"},
		Content:     "看看 BV1xx411c7mD，讲讲",
		Audio:       "/file/read/multimedia/voice/demo.webm",
		Quotes:      []QuotedMessage{{Role: RoleAssistant, Content: "被引用的消息"}},
		Attachments: []CachedAttachment{{Type: "image", Src: "/file/read/multimedia/image/demo.png"}},
		Timestamp:   12345,
	}})
	previousPush := PushMessageFunc
	var pushedType string
	var pushedRecord CachedMessage
	pushCount := 0
	PushMessageFunc = func(msgType string, data any) {
		if msgType != "user_message" {
			return
		}
		if record, ok := data.(CachedMessage); ok {
			pushedType = msgType
			pushedRecord = record
			pushCount++
		}
	}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	record := buildUserRecordWithID("m-card", []ContentItem{{Type: ContentText, Text: "看看 @V.101，讲讲"}})
	if record == nil {
		t.Fatal("转换后的用户消息应能构建展示记录")
	}
	if !syncUserRecord(record) {
		t.Fatal("正文变化时应更新缓存记录")
	}
	if pushCount != 1 || pushedType != "user_message" {
		t.Fatalf("应重新广播一次 user_message，实际 type=%q count=%d", pushedType, pushCount)
	}
	if pushedRecord.Content != "看看 @V.101，讲讲" || pushedRecord.Timestamp != 12345 {
		t.Fatalf("广播记录应保留原时间并换成句柄正文，实际 %+v", pushedRecord)
	}
	if pushedRecord.Audio == "" || len(pushedRecord.Quotes) != 1 || len(pushedRecord.Attachments) != 1 {
		t.Fatalf("资源转换不应丢失引用、附件或语音字段，实际 %+v", pushedRecord)
	}
	if !slices.Contains(pushedRecord.Categories, "voice") {
		t.Fatalf("语音分类应保留，实际 %v", pushedRecord.Categories)
	}
	for _, category := range pushedRecord.Categories {
		if category == "file" {
			t.Fatalf("网络句柄不应被分类为文件: %v", pushedRecord.Categories)
		}
	}
	if syncUserRecord(record) {
		t.Fatal("内容未变化时不应重复更新或广播")
	}
	if pushCount != 1 {
		t.Fatalf("内容未变化时不应重复广播，实际 %d 次", pushCount)
	}
}

func TestSyncUserRecordCreatesMissingEnvelopeRecord(t *testing.T) {
	withCardTestLocalDir(t)
	withCachedMessages(t, nil)
	previousPush := PushMessageFunc
	var pushed CachedMessage
	pushCount := 0
	PushMessageFunc = func(msgType string, data any) {
		if msgType == "user_message" {
			pushed, _ = data.(CachedMessage)
			pushCount++
		}
	}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	record := buildUserRecordWithID("m-url", []ContentItem{{Type: ContentText, Text: "@V.202"}})
	if record == nil {
		t.Fatal("网页信封转换后的消息应能构建展示记录")
	}
	if !syncUserRecord(record) {
		t.Fatal("入队阶段没有展示记录时应补建并广播")
	}
	if pushCount != 1 || pushed.ID != "m-url" || pushed.Content != "@V.202" {
		t.Fatalf("应广播补建的用户记录，实际 count=%d record=%+v", pushCount, pushed)
	}
}

func TestAdmitBilibiliTokensBroadcastsPendingThenReadyCard(t *testing.T) {
	setupConvertTest(t)
	previousPush := PushMessageFunc
	var pushed []CachedMessage
	PushMessageFunc = func(msgType string, data any) {
		if msgType != "user_message" {
			return
		}
		if record, ok := data.(CachedMessage); ok {
			pushed = append(pushed, record)
		}
	}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	raw := "【铁：我们细胞里的远祖残躯】\nhttps://www.bilibili.com/video/BV1qxBiBRENm/?share_source=copy_web"
	display, pending := admitBilibiliContentForDisplay(raw)
	if !pending {
		t.Fatal("尚未观看的 B 站视频入站记录应标记为处理中")
	}
	displayText, _ := display.(string)
	if !strings.Contains(displayText, "@V.") || strings.Contains(displayText, "bilibili.com") {
		t.Fatalf("入站展示正文应直接换成 @V 句柄，实际 %q", displayText)
	}

	immediate := buildUserRecordWithID("m-bili", display)
	if immediate == nil {
		t.Fatal("应能构建入站展示记录")
	}
	immediate.Pending = pending
	appendUserRecord(immediate)
	PushMessageFunc("user_message", *immediate)
	if len(pushed) != 1 || !pushed[0].Pending || !strings.Contains(pushed[0].Content, "@V.") {
		t.Fatalf("入站应立刻广播带处理中标记的句柄卡片，实际 %+v", pushed)
	}

	finished := buildUserRecordWithID("m-bili", displayText)
	if syncUserRecord(finished) != true {
		t.Fatal("观看完成后去掉处理中标记应更新并重推同一记录")
	}
	if len(pushed) != 2 || pushed[1].Pending || pushed[1].ID != "m-bili" {
		t.Fatalf("观看完成应广播就绪卡片，实际 %+v", pushed)
	}
}

func TestPushResourceCardSendsHandleOnlyContext(t *testing.T) {
	withCardTestLocalDir(t)
	withCachedMessages(t, nil)
	previousPush := PushMessageFunc
	var pushedType string
	var pushedContext PushContextData
	PushMessageFunc = func(msgType string, data any) {
		if msgType == "context" {
			pushedType = msgType
			pushedContext, _ = data.(PushContextData)
		}
	}
	t.Cleanup(func() { PushMessageFunc = previousPush })

	if !PushResourceCard("@V.007") {
		t.Fatal("@V 句柄应能推送卡片")
	}
	if pushedType != "context" || pushedContext.Content != "@V.007" || !pushedContext.Auto || pushedContext.Sender != "" {
		t.Fatalf("卡片应作为月华过程上下文发送纯句柄，实际 type=%q data=%+v", pushedType, pushedContext)
	}
	if len(cachedMessages) != 1 || cachedMessages[0].Role != RoleAssistant ||
		cachedMessages[0].Content != "@V.007" || cachedMessages[0].Sender != "" {
		t.Fatalf("卡片应写入助手消息缓存，实际 %+v", cachedMessages)
	}

	if PushResourceCard("@D.001") {
		t.Fatal("非网络句柄不应作为网页卡片推送")
	}
	if PushResourceCard("not-a-handle") {
		t.Fatal("非法句柄不应推送")
	}
	if len(cachedMessages) != 1 {
		t.Fatalf("无效句柄不应新增消息，实际 %d 条", len(cachedMessages))
	}
}
