package tool

import (
	"testing"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/platform"
)

func TestBuildToolContextForLocalPlatformUsesLocalSession(t *testing.T) {
	te := &ToolExecutor{}
	msg := &platform.ProcessedMessage{OriginalMessage: platform.Message{
		Platform:   "local",
		SenderID:   "local_user",
		SenderName: "本地用户",
		ID:         "msg_1",
		Content:    "在吗",
	}}
	ctx := te.buildToolContextForMsg(msg)
	want := chat.LocalSessionPrefix + "local_user"
	if got := ctx["sessionId"]; got != want {
		t.Fatalf("sessionId = %v, want %s", got, want)
	}
	if got := ctx["platform"]; got != "local" {
		t.Fatalf("platform = %v, want local", got)
	}
	if got := ctx["isGroup"]; got != false {
		t.Fatalf("isGroup = %v, want false", got)
	}
}

func TestBuildToolContextForGroupKeepsCalculatedSession(t *testing.T) {
	te := &ToolExecutor{}
	msg := &platform.ProcessedMessage{OriginalMessage: platform.Message{
		Platform: "lunar",
		GroupID:  "group_1",
		SenderID: "user_1",
		ID:       "msg_2",
		Content:  "群消息",
	}}
	ctx := te.buildToolContextForMsg(msg)
	if got := ctx["sessionId"]; got == chat.LocalSessionPrefix+"user_1" {
		t.Fatalf("群聊不应套用本地私聊 sessionId: %v", got)
	}
	if got := ctx["isGroup"]; got != true {
		t.Fatalf("isGroup = %v, want true", got)
	}
}
