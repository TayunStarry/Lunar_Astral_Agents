package persona

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/devmode"
)

// 开发者模式（system.developer 开启）只暂停人格 Tick 调度、人格出站推送与桌宠，
// 前端消息入口与用户消息回显保持原有运行状态不变。
func TestDeveloperModePausesPersonaWithoutBlockingFrontend(t *testing.T) {
	oldPush := PushMessageFunc
	var pushedKinds []string
	PushMessageFunc = func(kind string, _ any) { pushedKinds = append(pushedKinds, kind) }
	defer func() {
		PushMessageFunc = oldPush
		devmode.Set(false)
		ResetForDeveloperMode()
	}()

	devmode.Set(true)
	ResetForDeveloperMode()

	// 前端消息入口保持可用：通过 /write/message 仍可写入并回显 user_message。
	req := httptest.NewRequest(http.MethodPost, "/write/message", strings.NewReader(`{"messages":[{"id":"dev-mode-1","role":"user","content":"hello"}]}`))
	rec := httptest.NewRecorder()
	MessageBatchHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MessageBatchHandler 状态码=%d，期望 %d", rec.Code, http.StatusOK)
	}
	var resp BatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if !resp.Success {
		t.Fatalf("开发者模式不应拒绝前端消息，得到 %+v", resp)
	}
	if got := UnreadCount(); got != 1 {
		t.Fatalf("开发者模式前端消息应正常入队，未读数=%d", got)
	}
	if len(pushedKinds) != 1 || pushedKinds[0] != "user_message" {
		t.Fatalf("开发者模式应回显 user_message，实际推送=%v", pushedKinds)
	}

	// 人格内部调度与出站推送保持暂停。
	ResetForDeveloperMode()
	EnqueueIdleTurn(PersonaLunar)
	if got := UnreadCount(); got != 0 {
		t.Fatalf("开发者模式下 EnqueueIdleTurn 不应入队，未读数=%d", got)
	}
	if PushAssistantMusic("t", "s", 1, "", "", "", "", nil) {
		t.Fatal("开发者模式下 PushAssistantMusic 应拒绝推送")
	}
	if pushAssistantRaw("", "text", "hi", "", false) {
		t.Fatal("开发者模式下 pushAssistantRaw 应拒绝推送")
	}
	if len(pushedKinds) != 1 {
		t.Fatalf("开发者模式下不应产生人格推送，收到 %v", pushedKinds)
	}

	// 关闭开发者模式后恢复正常入队与出站推送。
	devmode.Set(false)
	ResetForDeveloperMode()
	EnqueueMessage(PostMessage{Role: RoleUser, Content: "hello again"})
	if got := UnreadCount(); got != 1 {
		t.Fatalf("关闭开发者模式后 EnqueueMessage 应恢复，未读数=%d", got)
	}
	if !pushAssistantRaw("", "text", "hi", "", true) {
		t.Fatal("关闭开发者模式后 pushAssistantRaw 应恢复")
	}
	if len(pushedKinds) != 3 { // 1 次 user_message(首条) + user_message(第二条) + context
		t.Fatalf("关闭开发者模式后推送次数=%d，期望 3 (%v)", len(pushedKinds), pushedKinds)
	}
}
