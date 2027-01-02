package persona

// pet_events_test.go 桌宠点击互动 / 用户投喂：运行时消息语义、路由与一轮应答闸门。

import (
	"testing"

	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestPetInteractionOncePerReplyRound(t *testing.T) {
	testenv.Isolate(t)
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	petInteractionPending.Store(false)
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
		petInteractionPending.Store(false)
	})

	prompt := "## 桌面互动\n（用户刚才隔着桌宠轻轻摸了摸月华的头）"
	EnqueueMessage(PostMessage{Role: RoleUser, Source: petInteractionSource, Content: prompt})
	EnqueueMessage(PostMessage{Role: RoleUser, Source: petInteractionSource, Content: prompt + " 第二次"})
	if got := UnreadCount(); got != 1 {
		t.Fatalf("月华回应前重复点击不应二次入队，实得 %d 条", got)
	}
	first := TakeUnreadContext()
	if len(first) != 1 || !first[0].ContextOnly || !isInternalSource(first[0].Source) {
		t.Fatalf("点击互动应作为只进上下文的运行时消息: %+v", first)
	}
	if got := RoutePersona(first); got != PersonaLunar {
		t.Fatalf("点击互动应固定路由到月华，实得 %s", got)
	}
	if got := lastConversationPartner(first); got != currentUserName() {
		t.Fatalf("点击互动的对话者应是真实用户 %q，实得 %q", currentUserName(), got)
	}

	// 月华完成本轮回应后释放名额，下一次点击才能再次触发。
	finishPetInteraction()
	EnqueueMessage(PostMessage{Role: RoleUser, Source: petInteractionSource, Content: prompt})
	if got := UnreadCount(); got != 1 {
		t.Fatalf("月华回应后下一次点击应能入队，实得 %d 条", got)
	}
}

// 用户投喂是独立的运行时事件：固定路由给月华、作为只进上下文的用户对话，
// 且不共享点击互动的一轮一次闸门，避免点击待回应时投喂提示被吞掉。
func TestPetFeedingMessageRoutesToLunarWithoutTouchGate(t *testing.T) {
	testenv.Isolate(t)
	unreadMu.Lock()
	unreadContext = nil
	turnContext = nil
	unreadMu.Unlock()
	petInteractionPending.Store(false)
	t.Cleanup(func() {
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
		petInteractionPending.Store(false)
	})

	touch := PostMessage{Role: RoleUser, Source: petInteractionSource, Content: "## 桌面互动\n（用户刚才摸了摸月华的头）"}
	feeding := PostMessage{
		Role:    RoleUser,
		Source:  petFeedingSource,
		Content: "## 桌宠投喂\n（用户刚才在小卖铺投喂月华吃了一份「蛋糕」）",
	}
	EnqueueMessage(touch)
	EnqueueMessage(feeding)
	if got := UnreadCount(); got != 2 {
		t.Fatalf("点击与投喂都应入队，实得 %d 条", got)
	}
	batch := TakeUnreadContext()
	if len(batch) != 2 {
		t.Fatalf("应取出 2 条运行时消息，实得 %+v", batch)
	}
	feedingOnly := batch[1:2]
	if !feedingOnly[0].ContextOnly || !isInternalSource(petFeedingSource) {
		t.Fatalf("投喂应作为只进上下文的运行时消息: %+v", feedingOnly[0])
	}
	if isIdleBatch(feedingOnly) {
		t.Fatal("投喂是月华与用户的对话，不应被当作空闲人格批次")
	}
	if got := RoutePersona(feedingOnly); got != PersonaLunar {
		t.Fatalf("投喂消息应固定路由到月华，实得 %s", got)
	}
	if got := lastConversationPartner(feedingOnly); got != currentUserName() {
		t.Fatalf("投喂消息的对话者应是真实用户 %q，实得 %q", currentUserName(), got)
	}
	pets, rest := splitPetDirectMessages([]PostMessage{
		feeding,
		{Role: RoleUser, Content: "@琉璃 帮我看下配置"},
	})
	if len(pets) != 1 || pets[0].Source != petFeedingSource || len(rest) != 1 {
		t.Fatalf("投喂消息应与真实消息拆开: pets=%+v rest=%+v", pets, rest)
	}

	// 此时点击互动的闸门仍处于待回应状态，但投喂仍可继续入队。
	EnqueueMessage(feeding)
	if got := UnreadCount(); got != 1 {
		t.Fatalf("点击待回应期间投喂不应被闸门拦截，实得 %d 条", got)
	}
	TakeUnreadContext()
	// 点击的防连点语义保持不变。
	EnqueueMessage(touch)
	if got := UnreadCount(); got != 0 {
		t.Fatalf("点击待回应期间重复点击仍应被拦截，实得 %d 条", got)
	}
	finishPetInteraction()
}
