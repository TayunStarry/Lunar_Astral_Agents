package eventlog

import (
	"testing"
	"time"
)

func ctxEntry(role, content, id string, at int64) ContextEntry {
	return ContextEntry{Role: role, Content: content, MessageID: id, At: time.UnixMilli(at)}
}

func TestProjectContextKeepsInboundThenOutbound(t *testing.T) {
	events := []Event{
		ev(1, "inbound_msg", `{"turn_id":"t1","sender_id":"u1","content":"在吗","message_id":"m1"}`),
		ev(2, "decision", `{"turn_id":"t1","thought":"回一句","reply_needed":true}`),
		ev(3, "tool_call", `{"turn_id":"t1","call_id":"c1","name":"query_memory","arguments":"{}","step":1}`),
		ev(4, "outbound_msg", `{"turn_id":"t1","kind":"text","content":"在的"}`),
	}

	got := ProjectContext("s1", events)
	if len(got) != 2 {
		t.Fatalf("只应投影入站/出站各 1 条，实际 %d: %+v", len(got), got)
	}
	if got[0].Role != "user" || got[0].MessageID != "m1" || got[0].Content != "在吗" {
		t.Fatalf("入站投影不对: %+v", got[0])
	}
	if got[1].Role != "assistant" || got[1].Content != "在的" {
		t.Fatalf("出站投影不对: %+v", got[1])
	}
}

func TestDiffContextMatchesByIDAndContent(t *testing.T) {
	base := int64(1700000000000)
	legacy := []ContextEntry{
		ctxEntry("user", "在吗", "m1", base),
		ctxEntry("user", "帮我查一下天气", "m2", base+1000),
		ctxEntry("user", "只有会话里有", "m3", base+2000),
	}
	events := []Event{
		ev(1, "inbound_msg", `{"turn_id":"t1","sender_id":"u1","content":"在吗","message_id":"m1"}`),
		ev(2, "inbound_msg", `{"turn_id":"t2","sender_id":"u1","content":"帮我查下天气","message_id":"m2"}`),
		ev(3, "outbound_msg", `{"turn_id":"t2","kind":"text","content":"晴"}`),
	}
	for i := range events {
		events[i].CreatedAt = time.UnixMilli(base + int64(i)*1000)
	}

	diff := DiffContext("s1", legacy, events)
	if diff.Matched != 1 {
		t.Fatalf("m1 应匹配成功，matched=%d mismatched=%d", diff.Matched, diff.Mismatched)
	}
	if diff.Mismatched != 1 || len(diff.Mismatches) != 1 || diff.Mismatches[0].MessageID != "m2" {
		t.Fatalf("m2 应作为正文差异，实际 %+v", diff.Mismatches)
	}
	if diff.OnlyLegacyCount != 1 || diff.OnlyLegacy[0].MessageID != "m3" {
		t.Fatalf("m3 应只在会话里: %+v", diff.OnlyLegacy)
	}
	if diff.OnlyProjectedCount != 1 || diff.OnlyProjected[0].Content != "晴" {
		t.Fatalf("出站回复应只在事件里: %+v", diff.OnlyProjected)
	}
}

func TestDiffContextPairsRepeatedOutboundByOrder(t *testing.T) {
	base := int64(1700000000000)
	legacy := []ContextEntry{
		ctxEntry("assistant", "好", "", base),
		ctxEntry("assistant", "好", "", base+1000),
	}
	events := []Event{
		{Seq: 1, SessionID: "s1", Type: "outbound_msg", Payload: []byte(`{"turn_id":"t1","kind":"text","content":"好"}`), CreatedAt: time.UnixMilli(base)},
		{Seq: 2, SessionID: "s1", Type: "outbound_msg", Payload: []byte(`{"turn_id":"t2","kind":"text","content":"好"}`), CreatedAt: time.UnixMilli(base + 1000)},
	}

	diff := DiffContext("s1", legacy, events)
	if diff.Matched != 2 || diff.OnlyLegacyCount != 0 || diff.OnlyProjectedCount != 0 {
		t.Fatalf("两条同文出站应各配一次: %+v", diff)
	}
}

func TestDiffContextClipsProjectionBeforeLegacyWindow(t *testing.T) {
	base := int64(1700000000000)
	legacy := []ContextEntry{ctxEntry("user", "今天的消息", "m10", base+10000)}
	events := []Event{
		{Seq: 1, SessionID: "s1", Type: "inbound_msg", Payload: []byte(`{"turn_id":"t1","sender_id":"u1","content":"很久以前","message_id":"m1"}`), CreatedAt: time.UnixMilli(base)},
		{Seq: 2, SessionID: "s1", Type: "inbound_msg", Payload: []byte(`{"turn_id":"t2","sender_id":"u1","content":"今天的消息","message_id":"m10"}`), CreatedAt: time.UnixMilli(base + 10000)},
	}

	diff := DiffContext("s1", legacy, events)
	if diff.ProjectedCount != 1 || diff.Matched != 1 {
		t.Fatalf("窗口外的事件不应计入投影: %+v", diff)
	}
	if diff.OnlyProjectedCount != 0 || diff.OnlyLegacyCount != 0 {
		t.Fatalf("窗口裁剪后不应有差异: %+v", diff)
	}
}
