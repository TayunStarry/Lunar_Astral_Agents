package eventlog

import (
	"encoding/json"
	"testing"
	"time"
)

func ev(seq int, typ, payload string) Event {
	return Event{
		Seq:       int64(seq),
		SessionID: "s1",
		Type:      typ,
		Payload:   json.RawMessage(payload),
		CreatedAt: time.UnixMilli(int64(1700000000000 + seq*1000)),
	}
}

func TestProjectConversationGroupsByTurn(t *testing.T) {
	events := []Event{
		ev(1, "inbound_msg", `{"turn_id":"t1","platform":"qq","group_id":"g1","sender_id":"u1","content":"在吗","message_id":"m1"}`),
		ev(2, "decision", `{"turn_id":"t1","thought":"随口回一句","reply_needed":true,"actions":["reply"]}`),
		ev(3, "tool_call", `{"turn_id":"t1","call_id":"c1","name":"query_memory","arguments":"{\"query\":\"在吗\"}","step":1}`),
		ev(4, "tool_result", `{"turn_id":"t1","call_id":"c1","name":"query_memory","ok":true,"content":"查到了","content_len":3,"step":1,"duration_ms":12}`),
		ev(5, "outbound_msg", `{"turn_id":"t1","kind":"text","content":"在的"}`),
		ev(6, "inbound_msg", `{"turn_id":"t2","platform":"qq","group_id":"g1","sender_id":"u2","content":"早","message_id":"m2"}`),
		ev(7, "outbound_msg", `{"turn_id":"t2","kind":"text","content":"早呀"}`),
	}

	conv := ProjectConversation("s1", events)
	if len(conv.Turns) != 2 {
		t.Fatalf("应按 turn 分成 2 组，实际 %d", len(conv.Turns))
	}

	first := conv.Turns[0]
	if first.TurnID != "t1" || len(first.Inbound) != 1 || first.Inbound[0].Content != "在吗" {
		t.Fatalf("第一回合入站不对: %+v", first)
	}
	if first.Decision == nil || first.Decision.Thought != "随口回一句" {
		t.Fatalf("第一回合决策缺失: %+v", first.Decision)
	}
	if len(first.Tools) != 1 {
		t.Fatalf("应有 1 组工具交换，实际 %d", len(first.Tools))
	}
	if first.Tools[0].Call == nil || first.Tools[0].Result == nil {
		t.Fatalf("调用与结果应配对: %+v", first.Tools[0])
	}
	if first.Tools[0].Result.Content != "查到了" || first.Tools[0].Call.Arguments != `{"query":"在吗"}` {
		t.Fatalf("工具字段不对: %+v", first.Tools[0])
	}
	if len(first.Outbound) != 1 || first.Outbound[0].Content != "在的" {
		t.Fatalf("第一回合出站不对: %+v", first.Outbound)
	}

	second := conv.Turns[1]
	if second.TurnID != "t2" || second.Decision != nil || len(second.Tools) != 0 {
		t.Fatalf("第二回合不应混入第一回合内容: %+v", second)
	}
}

func TestProjectConversationPairsOrphanResult(t *testing.T) {
	conv := ProjectConversation("s1", []Event{
		ev(1, "inbound_msg", `{"turn_id":"t1","platform":"qq","sender_id":"u1","content":"查"}`),
		ev(2, "tool_result", `{"turn_id":"t1","call_id":"c9","name":"web_search","ok":false,"content":"超时"}`),
	})
	if len(conv.Turns) != 1 || len(conv.Turns[0].Tools) != 1 {
		t.Fatalf("孤儿结果也应保留: %+v", conv.Turns)
	}
	if conv.Turns[0].Tools[0].Call != nil || conv.Turns[0].Tools[0].Result == nil {
		t.Fatalf("孤儿结果只应有 Result: %+v", conv.Turns[0].Tools[0])
	}
}

func TestProjectConversationRecordsTurnBoundary(t *testing.T) {
	conv := ProjectConversation("s1", []Event{
		ev(1, "turn_start", `{"turn_id":"t1"}`),
		ev(2, "inbound_msg", `{"turn_id":"t1","sender_id":"u1","content":"在吗"}`),
		ev(3, "turn_end", `{"turn_id":"t1","reason":"completed"}`),
	})
	if len(conv.Turns) != 1 {
		t.Fatalf("应有 1 个回合: %+v", conv.Turns)
	}
	turn := conv.Turns[0]
	if turn.StartedAt.IsZero() || !turn.StartedAt.Equal(time.UnixMilli(1700000001000)) {
		t.Fatalf("回合开始时间不对: %+v", turn.StartedAt)
	}
	if turn.EndReason != "completed" || turn.EndedAt.IsZero() {
		t.Fatalf("回合结束原因不对: %+v", turn)
	}
}

func TestProjectConversationRecordsSteps(t *testing.T) {
	conv := ProjectConversation("s1", []Event{
		ev(1, "turn_start", `{"turn_id":"t1"}`),
		ev(2, "step_start", `{"turn_id":"t1","step":1}`),
		ev(3, "step_end", `{"turn_id":"t1","step":1}`),
		ev(4, "step_start", `{"turn_id":"t1","step":2}`),
		ev(5, "step_end", `{"turn_id":"t1","step":2}`),
		ev(6, "turn_end", `{"turn_id":"t1","reason":"completed"}`),
	})
	turn := conv.Turns[0]
	if len(turn.Steps) != 2 {
		t.Fatalf("应有 2 步: %+v", turn.Steps)
	}
	if turn.Steps[0].Step != 1 || turn.Steps[0].EndedAt.IsZero() {
		t.Fatalf("第 1 步起止不完整: %+v", turn.Steps[0])
	}
	if turn.Steps[1].Step != 2 || turn.Steps[1].EndedAt.IsZero() {
		t.Fatalf("第 2 步起止不完整: %+v", turn.Steps[1])
	}
}

func TestProjectConversationRecordsSkip(t *testing.T) {
	conv := ProjectConversation("s1", []Event{
		ev(1, "inbound_msg", `{"turn_id":"t1","sender_id":"u1","content":"随便说说"}`),
		ev(2, "outbound_skip", `{"turn_id":"t1","reason":"没针对我，继续看","confidence":0.6}`),
	})
	if len(conv.Turns) != 1 {
		t.Fatalf("应有 1 个回合: %+v", conv.Turns)
	}
	turn := conv.Turns[0]
	if turn.Skip == nil || turn.Skip.Reason != "没针对我，继续看" {
		t.Fatalf("沉默原因应保留: %+v", turn)
	}
	if len(turn.Outbound) != 0 {
		t.Fatalf("沉默回合不应有出站: %+v", turn.Outbound)
	}
}

func TestProjectConversationIgnoresTickAndUnknown(t *testing.T) {
	conv := ProjectConversation("s1", []Event{
		ev(1, "tick", `{"id":"psyche.heartbeat"}`),
		ev(2, "future_event", `{"turn_id":"t1"}`),
	})
	if len(conv.Turns) != 0 {
		t.Fatalf("tick 与未知事件不应产生回合: %+v", conv.Turns)
	}
}
