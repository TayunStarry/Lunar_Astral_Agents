package eventlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func newTestStore(t *testing.T) Log {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE agent_events (
		seq        INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL DEFAULT '',
		type       TEXT NOT NULL,
		payload    TEXT NOT NULL DEFAULT '{}',
		created_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	return NewSQLStore(db)
}

func TestAppendAndSince(t *testing.T) {
	log := newTestStore(t)
	ctx := context.Background()

	first, err := log.Append(ctx, Event{
		SessionID: "psyche",
		Type:      "tick",
		Payload:   json.RawMessage(`{"id":"psyche.heartbeat"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := log.Append(ctx, Event{SessionID: "psyche", Type: "tick"})
	if err != nil {
		t.Fatal(err)
	}
	if second <= first {
		t.Fatalf("seq 应单调递增：first=%d second=%d", first, second)
	}
	if _, err := log.Append(ctx, Event{SessionID: "group:1", Type: "tick"}); err != nil {
		t.Fatal(err)
	}

	events, err := log.Since(ctx, "psyche", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("psyche 应有 2 条事件，实际 %d", len(events))
	}
	if events[0].Seq != first || events[1].Seq != second {
		t.Fatalf("事件应按 seq 升序返回: %+v", events)
	}
	if string(events[0].Payload) != `{"id":"psyche.heartbeat"}` {
		t.Fatalf("payload 应原样保留，实际 %s", events[0].Payload)
	}
	if events[1].Payload == nil || string(events[1].Payload) != "{}" {
		t.Fatalf("空 payload 应补成 {}，实际 %s", events[1].Payload)
	}

	// 按 seq 增量读：只拿 first 之后的那条。
	events, err = log.Since(ctx, "psyche", first, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Seq != second {
		t.Fatalf("增量读应只返回第二条: %+v", events)
	}
}

func TestTailReturnsLatestAscending(t *testing.T) {
	log := newTestStore(t)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		if _, err := log.Append(ctx, Event{SessionID: "s1", Type: "tick"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, Event{SessionID: "other", Type: "tick"}); err != nil {
		t.Fatal(err)
	}

	events, err := log.Tail(ctx, "s1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("应返回最近 2 条，实际 %d", len(events))
	}
	if events[0].Seq != 4 || events[1].Seq != 5 {
		t.Fatalf("Tail 应取最近两条并按 seq 升序: %+v", events)
	}
}

func TestSessionsListsRecentFirst(t *testing.T) {
	log := newTestStore(t)
	ctx := context.Background()
	base := time.UnixMilli(1700000000000)
	for _, e := range []Event{
		{SessionID: "old", Type: "tick", CreatedAt: base},
		{SessionID: "new", Type: "tick", CreatedAt: base.Add(2 * time.Second)},
		{SessionID: "new", Type: "tick", CreatedAt: base.Add(3 * time.Second)},
	} {
		if _, err := log.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	list, err := log.Sessions(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应有 2 个会话: %+v", list)
	}
	if list[0].SessionID != "new" || list[0].Events != 2 {
		t.Fatalf("最近会话应排第一: %+v", list)
	}
	if list[0].LastAt.Before(base) {
		t.Fatalf("最后时间不对: %+v", list[0])
	}
}

func TestNopAndNilStore(t *testing.T) {
	ctx := context.Background()
	for _, log := range []Log{Nop(), NewSQLStore(nil)} {
		seq, err := log.Append(ctx, Event{Type: "tick"})
		if err != nil || seq != 0 {
			t.Fatalf("Nop Append 应无错返回 0: seq=%d err=%v", seq, err)
		}
		events, err := log.Since(ctx, "x", 0, 10)
		if err != nil || events != nil {
			t.Fatalf("Nop Since 应返回空: %+v %v", events, err)
		}
		if tail, err := log.Tail(ctx, "x", 10); err != nil || tail != nil {
			t.Fatalf("Nop Tail 应返回空: %+v %v", tail, err)
		}
		if list, err := log.Sessions(ctx, 10); err != nil || list != nil {
			t.Fatalf("Nop Sessions 应返回空: %+v %v", list, err)
		}
	}
}
