package webui

import (
	"testing"
	"time"

	"YaraFlow/internal/chat"
)

func resetMessageEventState() {
	msgBufferMu.Lock()
	msgBuffer = nil
	msgSeq = 0
	msgBufferMu.Unlock()
}

// 只有 MsgID+SenderID 的本地消息必须照常进入缓冲区并分配 SSE 序号，不能被过滤。
func TestPushMessageStatusKeepsLocalMessage(t *testing.T) {
	resetMessageEventState()

	PushMessageStatus(MessageStatusEvent{
		Type:     "pipeline_start",
		MsgID:    "m_local",
		SenderID: "local_user",
	})

	events := GetRecentMessageEvents(1)
	if len(events) != 1 {
		t.Fatalf("expected 1 buffered event, got %d", len(events))
	}
	if events[0].MsgID != "m_local" {
		t.Fatalf("msg_id = %q, want m_local", events[0].MsgID)
	}
	if events[0].Seq == 0 {
		t.Fatal("event Seq not assigned")
	}
}

// 缺少 MsgID 时无法定位会话，不应计算已读状态（旧条件会因 SenderID 非空误判）。
func TestPushMessageStatusRequiresMsgID(t *testing.T) {
	resetMessageEventState()

	sender := "sender_without_msg_id"
	sid := chat.CalculateSessionIDWithInfo(&chat.SessionInfo{
		Platform: "lunar",
		UserID:   sender,
	})
	sess := chat.DefaultChatManager.GetOrCreateSession(sid, sender, "")
	sess.LastReplyTime = time.Now().UnixMilli() + 60_000

	PushMessageStatus(MessageStatusEvent{
		Type:     "pipeline_start",
		SenderID: sender,
	})

	events := GetRecentMessageEvents(1)
	if len(events) != 1 {
		t.Fatalf("expected 1 buffered event, got %d", len(events))
	}
	if events[0].IsRead {
		t.Fatal("event without msg_id must not be marked as read")
	}
}
