package processor

import (
	"strings"
	"testing"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

func testSpeakers() map[string]chat.MessageSpeaker {
	return map[string]chat.MessageSpeaker{
		"m1": {SenderID: "1001", SenderName: "小明"},
		"m2": {SenderID: "1002", SenderName: "小红"},
		"m3": {SenderID: "9999", SenderName: "语瞳"},
	}
}

func testMessages() []llm.ChatMessage {
	return []llm.ChatMessage{
		{Role: "system", Content: "下面是未读消息，请重点关注"},
		{Role: "user", Content: "[m1] 10:00:00, 小明: 今天好累"},
		{Role: "user", Content: "[m2] 10:00:01, 小红: 早点休息"},
		{Role: "assistant", Content: "[m3] 10:00:02, 语瞳(你): 都好呀"},
	}
}

func TestRenderJudgeTranscriptUsesPlannerTarget(t *testing.T) {
	msgs := testMessages()
	speakers := testSpeakers()

	// Planner 点名回复更早的 m1，最后一条 m2 只是群友。
	out := renderJudgeTranscript(msgs, speakers, "1001", "小明", true, 3000)
	if !strings.Contains(out, "[对方·小明#1001] 今天好累") {
		t.Errorf("target line should be marked as 对方:\n%s", out)
	}
	if !strings.Contains(out, "[群友·小红#1002] 早点休息") {
		t.Errorf("last speaker should be 群友 when not target:\n%s", out)
	}
	if !strings.Contains(out, "[你] 都好呀") {
		t.Errorf("assistant line should be 你:\n%s", out)
	}
	if !strings.Contains(out, "--- 以下是本轮未读消息 ---") {
		t.Errorf("unread marker should be kept:\n%s", out)
	}
}

func TestRenderJudgeTranscriptFallbackTarget(t *testing.T) {
	out := renderJudgeTranscript(testMessages(), testSpeakers(), "", "", true, 3000)
	if !strings.Contains(out, "[群友·小明#1001] 今天好累") {
		t.Errorf("non-target should be 群友:\n%s", out)
	}
}

func TestRenderJudgeTranscriptPrivate(t *testing.T) {
	out := renderJudgeTranscript(testMessages(), testSpeakers(), "", "", false, 3000)
	if !strings.Contains(out, "[对方·小明#1001] 今天好累") || !strings.Contains(out, "[对方·小红#1002] 早点休息") {
		t.Errorf("private chat lines should all be 对方:\n%s", out)
	}
}

func TestRenderJudgeTranscriptTruncatesOldest(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "user", Content: "[m1] 10:00:00, 小明: " + strings.Repeat("旧", 2000)},
		{Role: "user", Content: "[m2] 10:00:01, 小红: 新消息"},
	}
	out := renderJudgeTranscript(msgs, testSpeakers(), "1002", "小红", true, 1000)
	if strings.Contains(out, "旧") {
		t.Errorf("oldest line should be dropped:\n%s", out)
	}
	if !strings.Contains(out, "[对方·小红#1002] 新消息") {
		t.Errorf("newest line should be kept:\n%s", out)
	}
}

func TestResolveReplyTargetPrefersPlannerTarget(t *testing.T) {
	msg := &platform.Message{SenderID: "1002", SenderName: "小红"}
	id, name := resolveReplyTarget(testMessages(), testSpeakers(), &types.DecisionResult{TargetMessageID: "m1"}, msg)
	if id != "1001" || name != "小明" {
		t.Errorf("target = %s/%s, want 1001/小明", id, name)
	}
}

func TestResolveReplyTargetFallsBackToLast(t *testing.T) {
	msg := &platform.Message{SenderID: "1002", SenderName: "小红"}
	id, name := resolveReplyTarget([]llm.ChatMessage{
		{Role: "user", Content: "[m2] 10:00:01, 小红: 早点休息"},
	}, testSpeakers(), nil, msg)
	if id != "1002" || name != "小红" {
		t.Errorf("fallback target = %s/%s, want 1002/小红", id, name)
	}
}

func TestBuildJudgeScene(t *testing.T) {
	msg := &platform.Message{GroupID: "g1", GroupName: "家人群"}
	scene := buildJudgeScene(msg, testMessages())
	if !strings.Contains(scene, "家人群") {
		t.Errorf("scene should include group name: %s", scene)
	}
	if !strings.Contains(scene, "小明") || !strings.Contains(scene, "小红") {
		t.Errorf("scene should include visible speakers: %s", scene)
	}
}
