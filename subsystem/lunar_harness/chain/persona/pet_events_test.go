package persona

// pet_events_test.go 桌宠点击互动：运行时消息语义 + 一轮应答只触发一次。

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
