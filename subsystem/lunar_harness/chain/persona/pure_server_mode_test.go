package persona

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/runmode"
)

func TestPureServerModePausesPersonaEntryPoints(t *testing.T) {
	oldPush := PushMessageFunc
	pushed := 0
	PushMessageFunc = func(string, any) { pushed++ }
	defer func() {
		PushMessageFunc = oldPush
		runmode.SetPureServerMode(false)
		ResetForPureServerMode()
	}()

	runmode.SetPureServerMode(true)
	ResetForPureServerMode()

	EnqueueMessage(PostMessage{Role: RoleUser, Content: "hello"})
	if got := UnreadCount(); got != 0 {
		t.Fatalf("纯服务器模式下 EnqueueMessage 不应入队，未读数=%d", got)
	}
	EnqueueIdleTurn(PersonaLunar)
	if got := UnreadCount(); got != 0 {
		t.Fatalf("纯服务器模式下 EnqueueIdleTurn 不应入队，未读数=%d", got)
	}
	if PushAssistantMusic("t", "s", 1, "", "", "", "", nil) {
		t.Fatal("纯服务器模式下 PushAssistantMusic 应拒绝推送")
	}
	if pushAssistantRaw("", "text", "hi", "", false) {
		t.Fatal("纯服务器模式下 pushAssistantRaw 应拒绝推送")
	}
	if pushed != 0 {
		t.Fatalf("纯服务器模式下不应触发前端推送，收到 %d 次", pushed)
	}

	req := httptest.NewRequest(http.MethodPost, "/write/message", strings.NewReader(`{"messages":[{"role":"user","content":"hello"}]}`))
	rec := httptest.NewRecorder()
	MessageBatchHandler(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("MessageBatchHandler 状态码=%d，期望 %d", rec.Code, http.StatusServiceUnavailable)
	}
	var resp BatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if resp.Success || resp.Error == "" {
		t.Fatalf("期望明确失败响应，得到 %+v", resp)
	}

	// 关闭后恢复正常入队与出站推送。
	runmode.SetPureServerMode(false)
	ResetForPureServerMode()
	EnqueueMessage(PostMessage{Role: RoleUser, Content: "hello again"})
	if got := UnreadCount(); got != 1 {
		t.Fatalf("关闭纯服务器模式后 EnqueueMessage 应恢复，未读数=%d", got)
	}
	if !pushAssistantRaw("", "text", "hi", "", true) {
		t.Fatal("关闭纯服务器模式后 pushAssistantRaw 应恢复")
	}
	if pushed != 2 { // 1 次 user_message + 1 次 context
		t.Fatalf("关闭纯服务器模式后推送次数=%d，期望 2", pushed)
	}
}
