package tool

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/spill"
)

// newEventLogTestStore 建一个只含 agent_events 的内存库并设为默认。
func newEventLogTestStore(t *testing.T) {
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
	eventlog.SetDefault(eventlog.NewSQLStore(db))
	t.Cleanup(func() { eventlog.SetDefault(nil) })
}

func TestRecordTurnEvents(t *testing.T) {
	newEventLogTestStore(t)
	msg := &platform.Message{ID: "m1", Platform: "qq", GroupID: "g1"}

	RecordTurnStartEvent(msg, "m1")
	RecordTurnEndEvent(msg, "m1", "completed")

	events, err := eventlog.Default().Since(context.Background(), chat.CalculateSessionID(msg), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Type != "turn_start" || events[1].Type != "turn_end" {
		t.Fatalf("应写入 turn_start + turn_end: %+v", events)
	}
	var payload struct {
		TurnID string `json:"turn_id"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(events[1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.TurnID != "m1" || payload.Reason != "completed" {
		t.Fatalf("turn_end 字段不对: %+v", payload)
	}
}

// 大结果进事件日志时：正文只留预览，全文进 spill，回放能按 id 取回。
func TestRecordToolResultSpillsLargeContent(t *testing.T) {
	newEventLogTestStore(t)

	store := spill.New(t.TempDir())
	spill.SetDefault(store)
	t.Cleanup(func() { spill.SetDefault(nil) })

	msg := &platform.Message{ID: "m_turn_1", Platform: "qq", GroupID: "g1"}
	big := strings.Repeat("字", 5000)
	RecordToolResultEvent(msg, "m_turn_1", "call_1", "web_search", true, big, time.Now(), 2)

	events, err := eventlog.Default().Since(context.Background(), chat.CalculateSessionID(msg), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("应写入 1 条事件，实际 %d", len(events))
	}

	var payload struct {
		CallID     string `json:"call_id"`
		TurnID     string `json:"turn_id"`
		Content    string `json:"content"`
		ContentLen int    `json:"content_len"`
		Truncated  bool   `json:"truncated"`
		SpillID    string `json:"spill_id"`
	}
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.CallID != "call_1" || payload.TurnID != "m_turn_1" {
		t.Fatalf("配对字段不对: %+v", payload)
	}
	if !payload.Truncated || payload.ContentLen != 5000 {
		t.Fatalf("应标记截断且保留原长度: %+v", payload)
	}
	if got := len([]rune(payload.Content)); got != eventlog.ToolEventContentLimit {
		t.Fatalf("预览应保留 %d 字，实际 %d", eventlog.ToolEventContentLimit, got)
	}
	if payload.SpillID == "" {
		t.Fatal("大结果应写入 spill 并带上 spill_id")
	}
	full, err := store.Get(payload.SpillID)
	if err != nil {
		t.Fatal(err)
	}
	if full != big {
		t.Fatalf("spill 全文不一致: got %d runes", len([]rune(full)))
	}
}
