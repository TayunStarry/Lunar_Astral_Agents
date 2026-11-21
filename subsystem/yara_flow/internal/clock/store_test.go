package clock

import (
	"path/filepath"
	"testing"
	"time"
)

func TestFileStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clock_schedules.json")
	s := NewFileStore(path)

	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("missing file should load empty, got %d", len(got))
	}

	want := []State{
		{
			Schedule: Schedule{ID: "psyche.heartbeat", Scope: "psyche", Class: Business, Every: 10 * time.Second, Reason: "heartbeat"},
			NextAt:   testStart.Add(10 * time.Second),
		},
		{
			Schedule: Schedule{ID: "relay.once", At: testStart.Add(time.Hour)},
			NextAt:   testStart.Add(time.Hour),
			Paused:   true,
		},
	}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}

	got, err = s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 states, got %d", len(got))
	}
	if got[0].ID != "psyche.heartbeat" || got[0].Every != 10*time.Second || !got[0].NextAt.Equal(want[0].NextAt) {
		t.Fatalf("first state mismatch: %+v", got[0])
	}
	if got[1].ID != "relay.once" || !got[1].Paused || !got[1].NextAt.Equal(want[1].NextAt) {
		t.Fatalf("second state mismatch: %+v", got[1])
	}
}
