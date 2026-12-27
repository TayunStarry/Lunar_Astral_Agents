package logcore

import (
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func TestSweepPrunesExpiredSegmentsAtRuntime(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	clock := func() time.Time { return now }
	opts := PersistOptions{Dir: dir, SegmentBytes: 1, RetentionDays: 1, MaxBytes: -1, Now: clock}
	s, err := NewPersistentStore(opts)
	if err != nil {
		t.Fatalf("NewPersistentStore: %v", err)
	}
	defer s.Close()
	for i := 0; i < 3; i++ {
		s.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Code: "SWEEP_TEST", Message: "expired segment payload"})
	}
	// 未过期时不清理。
	if segs, events := s.Sweep(); segs != 0 || events != 0 {
		t.Fatalf("fresh logs must not be swept: segs=%d events=%d", segs, events)
	}
	now = now.Add(72 * time.Hour)
	segs, events := s.Sweep()
	if segs == 0 || events == 0 {
		t.Fatalf("expired segments should be swept: segs=%d events=%d", segs, events)
	}
	info := s.Persistence()
	if info.DroppedSegments == 0 || info.DroppedEvents == 0 {
		t.Fatalf("persistence stats should report automatic cleanup: %+v", info)
	}
	if info.LastError != "" {
		t.Fatalf("unexpected sweep error: %s", info.LastError)
	}
	all := s.QueryAll(contract.LogQuery{Limit: -1})
	foundGap := false
	for _, ev := range all {
		if ev.Code == "LOG_GAP_DETECTED" {
			foundGap = true
			if contract.StringValue(ev.Attrs["retention_days"]) != "1" {
				t.Fatalf("gap notice should record retention policy: %+v", ev.Attrs)
			}
		}
	}
	if !foundGap {
		t.Fatalf("runtime sweep should emit LOG_GAP_DETECTED, got %+v", all)
	}
}
