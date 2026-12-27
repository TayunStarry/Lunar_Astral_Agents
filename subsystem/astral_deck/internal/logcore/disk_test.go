package logcore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func TestPersistentStoreSegmentsReplayAndContinueSeq(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	opts := PersistOptions{Dir: dir, SegmentBytes: 260, RetentionDays: 30, MaxBytes: 1 << 20, Now: fixedClock(now)}
	s, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	for i := 0; i < 18; i++ {
		ev := s.Append(contract.LogEvent{
			Timestamp: now.Add(time.Duration(i) * time.Second),
			Level:     contract.LevelInfo,
			Code:      "PERSIST_TEST",
			Component: "test",
			Message:   "persisted event with enough payload to trigger rotation",
			Attrs:     map[string]any{"index": i, "nested": map[string]any{"k": "v"}},
			Payload:   strings.Repeat("payload-line\n", 2),
		})
		if ev.Seq != uint64(i+1) {
			t.Fatalf("append seq = %d, want %d", ev.Seq, i+1)
		}
	}
	info := s.Persistence()
	if !info.Enabled || info.Segments < 2 || info.Bytes <= 0 || info.EarliestSeq != 1 || info.LatestSeq != 18 {
		t.Fatalf("persistence info unexpected: %+v", info)
	}
	if info.LastError != "" {
		t.Fatalf("unexpected persistence error: %s", info.LastError)
	}
	if info.ActiveFile == "" {
		t.Fatalf("active file not reported")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if s.Persistence().ActiveFile != "" {
		t.Fatalf("active file still present after Close")
	}

	s2, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	all := s2.QueryAll(contract.LogQuery{Limit: -1})
	if len(all) != 18 {
		t.Fatalf("replayed %d events, want 18", len(all))
	}
	for i, ev := range all {
		if ev.Seq != uint64(i+1) || ev.Code != "PERSIST_TEST" || ev.ID == "" {
			t.Fatalf("replayed event %d has wrong identity: %+v", i, ev)
		}
		if !ev.Timestamp.Equal(now.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("replayed timestamp lost: %v", ev.Timestamp)
		}
	}
	if got := contract.StringValue(all[3].Attrs["index"]); got != "3" {
		t.Fatalf("attrs not preserved: %v", all[3].Attrs)
	}
	next := s2.Append(contract.LogEvent{Timestamp: now.Add(time.Minute), Level: contract.LevelInfo, Message: "after restart"})
	if next.Seq != 19 {
		t.Fatalf("seq after restart = %d, want 19", next.Seq)
	}
	info2 := s2.Persistence()
	if info2.DroppedSegments != 0 || info2.DroppedEvents != 0 || info2.CorruptLines != 0 {
		t.Fatalf("clean reopen must not report gaps/corruption: %+v", info2)
	}
}

func TestPersistentStoreAgeRetentionLogsGapOnce(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.Local)
	opts := PersistOptions{Dir: dir, SegmentBytes: 1 << 20, RetentionDays: 7, MaxBytes: 1 << 20, Now: fixedClock(t0)}
	s, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	for i := 0; i < 3; i++ {
		s.Append(contract.LogEvent{Timestamp: t0.Add(time.Duration(i) * time.Second), Level: contract.LevelInfo, Message: "old"})
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	later := t0.Add(10 * 24 * time.Hour)
	opts.Now = fixedClock(later)
	s2, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("reopen after retention: %v", err)
	}
	all := s2.QueryAll(contract.LogQuery{Limit: -1})
	if len(all) != 1 || all[0].Code != "LOG_GAP_DETECTED" {
		t.Fatalf("expected only gap event after all history expired, got %+v", all)
	}
	gap := all[0]
	if gap.Seq != 4 || !gap.Important || gap.Level != contract.LevelWarn || gap.Component != "logcore/disk" {
		t.Fatalf("gap event shape wrong: %+v", gap)
	}
	if !strings.Contains(gap.Message, "1 段 / 3 条") || contract.StringValue(gap.Attrs["dropped_events"]) != "3" {
		t.Fatalf("gap event details wrong: %+v", gap)
	}
	info := s2.Persistence()
	if info.DroppedSegments != 1 || info.DroppedEvents != 3 || info.Segments != 1 {
		t.Fatalf("persistence info after retention: %+v", info)
	}
	next := s2.Append(contract.LogEvent{Timestamp: later, Level: contract.LevelInfo, Message: "new"})
	if next.Seq != 5 {
		t.Fatalf("seq after gap event = %d, want 5", next.Seq)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("close s2: %v", err)
	}

	// Reopening the next day must not emit a second gap notice.
	opts.Now = fixedClock(later.Add(24 * time.Hour))
	s3, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("reopen s3: %v", err)
	}
	defer s3.Close()
	all3 := s3.QueryAll(contract.LogQuery{Limit: -1})
	if len(all3) != 2 || all3[0].Seq != 4 || all3[1].Seq != 5 {
		t.Fatalf("reopen should preserve gap event and new event without duplicating: %+v", all3)
	}
	if info3 := s3.Persistence(); info3.DroppedSegments != 0 || info3.DroppedEvents != 0 {
		t.Fatalf("second reopen should not report new drops: %+v", info3)
	}
}

func TestPersistentStoreMaxBytesDropsOldestSegments(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	opts := PersistOptions{Dir: dir, SegmentBytes: 300, RetentionDays: -1, MaxBytes: 1200, Now: fixedClock(now)}
	s, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	for i := 0; i < 24; i++ {
		s.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Code: "SIZE_TEST", Message: "rotation and max-byte retention test entry", Attrs: map[string]any{"i": i}})
	}
	info := s.Persistence()
	if info.DroppedSegments == 0 || info.DroppedEvents == 0 {
		t.Fatalf("expected size cap to drop segments: %+v", info)
	}
	if info.Bytes > opts.MaxBytes {
		t.Fatalf("persisted bytes %d exceed max %d", info.Bytes, opts.MaxBytes)
	}
	if info.EarliestSeq <= 1 {
		t.Fatalf("earliest retained seq should advance past dropped events: %+v", info)
	}
	if info.LastError != "" {
		t.Fatalf("unexpected error: %s", info.LastError)
	}
	lastSeq := info.LatestSeq
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	all := s2.QueryAll(contract.LogQuery{Limit: -1})
	var gaps []contract.LogEvent
	for i, ev := range all {
		if ev.Code == "LOG_GAP_DETECTED" {
			gaps = append(gaps, ev)
		}
		if i > 0 && ev.Seq <= all[i-1].Seq {
			t.Fatalf("seq not strictly increasing after retention replay: %+v", all)
		}
	}
	if len(gaps) == 0 {
		t.Fatalf("runtime retention must emit persisted gap notice, got %+v", all)
	}
	if contract.StringValue(gaps[0].Attrs["dropped_events"]) == "0" || gaps[0].Seq <= 24 {
		t.Fatalf("gap notice shape wrong: %+v", gaps[0])
	}
	last := all[len(all)-1]
	if last.Seq != lastSeq {
		t.Fatalf("latest seq changed across reopen: got %d want %d", last.Seq, lastSeq)
	}
	if all[0].Seq <= 1 {
		t.Fatalf("replayed events should start after dropped earliest seq: %+v", all[0])
	}
}

func TestPersistentStoreSkipsCorruptLinesAndReports(t *testing.T) {
	dir := t.TempDir()
	name := "events-1766000000000000000-000000000001.jsonl"
	path := filepath.Join(dir, name)
	valid1, _ := json.Marshal(contract.LogEvent{Schema: "log/v1", ID: "evt-a", Seq: 1, Timestamp: time.Now(), Level: "INFO", Message: "first"})
	valid2, _ := json.Marshal(contract.LogEvent{Schema: "log/v1", ID: "evt-b", Seq: 2, Timestamp: time.Now(), Level: "INFO", Message: "second"})
	content := string(valid1) + "\n{not valid json\n\n" + string(valid2) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	opts := PersistOptions{Dir: dir, RetentionDays: -1, MaxBytes: -1, Now: fixedClock(time.Now())}
	s, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	defer s.Close()
	all := s.QueryAll(contract.LogQuery{Limit: -1})
	if len(all) != 3 || all[0].ID != "evt-a" || all[1].ID != "evt-b" || all[2].Code != "LOG_CORRUPT_SKIPPED" {
		t.Fatalf("unexpected replay with corrupt line: %+v", all)
	}
	if all[2].Seq != 3 || !all[2].Important || all[2].Level != contract.LevelWarn {
		t.Fatalf("corrupt notice shape wrong: %+v", all[2])
	}
	if info := s.Persistence(); info.CorruptLines != 1 {
		t.Fatalf("corrupt lines = %d, want 1", info.CorruptLines)
	}
}

func TestPersistentStoreValidationErrors(t *testing.T) {
	if _, err := NewPersistentStore(PersistOptions{}); err == nil {
		t.Fatal("empty dir must error")
	}
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if _, err := NewPersistentStore(PersistOptions{Dir: file}); err == nil {
		t.Fatal("file path as dir must error")
	}
	memory := NewStore()
	if info := memory.Persistence(); info.Enabled {
		t.Fatalf("memory store should report disabled persistence: %+v", info)
	}
	if err := memory.Close(); err != nil {
		t.Fatalf("memory Close: %v", err)
	}
}

func TestClearRemovesMemoryAndDiskSegments(t *testing.T) {
	dir := t.TempDir()
	st, err := NewPersistentStore(PersistOptions{Dir: dir, SegmentBytes: 1 << 10, RetentionDays: -1, MaxBytes: -1})
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	for i := 0; i < 5; i++ {
		st.Append(contract.LogEvent{Level: contract.LevelInfo, Message: fmt.Sprintf("历史日志 %d", i)})
	}
	before := st.LatestSeq()
	if removed, err := st.Clear(); err != nil || removed != 5 {
		t.Fatalf("Clear = %d, %v; want 5, nil", removed, err)
	}
	if st.Count() != 0 || st.LatestSeq() != before {
		t.Fatalf("清空后 count=%d seq=%d, 期望 count=0 seq=%d", st.Count(), st.LatestSeq(), before)
	}
	if info := st.Persistence(); info.Segments != 0 || info.Bytes != 0 || info.EarliestSeq != 0 {
		t.Fatalf("清空后磁盘状态未归零: %+v", info)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), segmentPrefix) {
			t.Fatalf("清空后仍残留日志分段: %s", ent.Name())
		}
	}
	ev := st.Append(contract.LogEvent{Level: contract.LevelWarn, Message: "清空后的新日志"})
	if ev.Seq <= before {
		t.Fatalf("清空后序号应继续递增: got %d before %d", ev.Seq, before)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewPersistentStore(PersistOptions{Dir: dir, RetentionDays: -1, MaxBytes: -1})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	q := reopened.Query(contract.LogQuery{Limit: -1})
	if q.Total != 1 || q.Items[0].Message != "清空后的新日志" {
		t.Fatalf("回放应只剩清空后的新日志: %+v", q.Items)
	}
}
