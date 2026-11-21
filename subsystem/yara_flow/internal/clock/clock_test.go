package clock

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var testStart = time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)

type recordSink struct {
	mu    sync.Mutex
	ticks []Tick
}

func (r *recordSink) Emit(_ context.Context, t Tick) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ticks = append(r.ticks, t)
	return nil
}

func (r *recordSink) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.ticks))
	for _, t := range r.ticks {
		out = append(out, t.ID)
	}
	return out
}

func TestRegisterValidation(t *testing.T) {
	f := NewFake(testStart)
	cases := []struct {
		name string
		s    Schedule
	}{
		{"empty id", Schedule{Every: time.Second}},
		{"no every no at", Schedule{ID: "x"}},
		{"both every and at", Schedule{ID: "x", Every: time.Second, At: testStart}},
		{"negative every", Schedule{ID: "x", Every: -time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.Register(tc.s); !errors.Is(err, ErrInvalidSchedule) {
				t.Fatalf("want ErrInvalidSchedule, got %v", err)
			}
		})
	}
}

func TestEveryFiresOnTime(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(Schedule{ID: "heartbeat", Scope: "psyche", Every: 10 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(9 * time.Second); len(got) != 0 {
		t.Fatalf("9s should not fire, got %d", len(got))
	}
	got := f.Advance(time.Second)
	if len(got) != 1 {
		t.Fatalf("10s should fire once, got %d", len(got))
	}
	if !got[0].FiredAt.Equal(testStart.Add(10 * time.Second)) {
		t.Fatalf("fired at %v", got[0].FiredAt)
	}
	if len(f.Advance(10*time.Second)) != 1 {
		t.Fatal("second period should fire")
	}
}

func TestOneShotRemoved(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(Schedule{ID: "once", At: testStart.Add(5 * time.Second), Reason: "relay"}); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(4 * time.Second); len(got) != 0 {
		t.Fatalf("should not fire yet, got %d", len(got))
	}
	if got := f.Advance(time.Second); len(got) != 1 {
		t.Fatalf("should fire once, got %d", len(got))
	}
	if got := f.Advance(time.Minute); len(got) != 0 {
		t.Fatalf("one-shot must not fire again, got %d", len(got))
	}
	if views := f.Next(0); len(views) != 0 {
		t.Fatalf("one-shot should be removed, got %d views", len(views))
	}
}

func TestPauseAndResume(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(Schedule{ID: "job", Every: 10 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := f.Pause("job"); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(time.Minute); len(got) != 0 {
		t.Fatalf("paused should not fire, got %d", len(got))
	}
	if err := f.Resume("job"); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(10 * time.Second); len(got) != 1 {
		t.Fatalf("resumed should fire, got %d", len(got))
	}
	if err := f.Pause("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestNextSorted(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(
		Schedule{ID: "slow", Every: time.Hour},
		Schedule{ID: "fast", Every: time.Second},
	); err != nil {
		t.Fatal(err)
	}
	views := f.Next(0)
	if len(views) != 2 || views[0].ID != "fast" || views[1].ID != "slow" {
		t.Fatalf("want [fast slow], got %+v", views)
	}
}

func TestRegisterReplaces(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(Schedule{ID: "job", Every: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := f.Register(Schedule{ID: "job", Every: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(2 * time.Second); len(got) != 0 {
		t.Fatalf("replaced schedule should use new interval, got %d", len(got))
	}
	if views := f.Next(0); len(views) != 1 || views[0].Every != time.Hour {
		t.Fatalf("want replaced view, got %+v", views)
	}
}

// 时钟不做配额：到点就发，做不做由消费方决定。
func TestClockDoesNotEnforceQuota(t *testing.T) {
	f := NewFake(testStart)
	if err := f.Register(Schedule{ID: "every-second", Every: time.Second}); err != nil {
		t.Fatal(err)
	}
	fired := 0
	for i := 0; i < 10; i++ {
		fired += len(f.Advance(time.Second))
	}
	if fired != 10 {
		t.Fatalf("clock should fire every period, want 10, got %d", fired)
	}
}

// 同一时刻到期时，只按到期时间和 ID 排序；时钟没有业务优先级。
func TestDueOrderByTimeThenID(t *testing.T) {
	sink := &recordSink{}
	f := NewFake(testStart, WithSink(sink))
	if err := f.Register(
		Schedule{ID: "b", Every: 10 * time.Second},
		Schedule{ID: "a", Every: 10 * time.Second},
	); err != nil {
		t.Fatal(err)
	}
	f.Advance(10 * time.Second)
	ids := sink.ids()
	if len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("want [a b], got %v", ids)
	}
}

func TestRunStopsOnContext(t *testing.T) {
	d := New(WithTickInterval(time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := d.Run(ctx); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("want context error, got %v", err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel2()
	if err := d.Run(ctx2); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("second run should also stop with context error, got %v", err)
	}
}

// ---------- 持久化 ----------

type memStore struct {
	mu     sync.Mutex
	states []State
}

func (m *memStore) Load() ([]State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]State(nil), m.states...), nil
}

func (m *memStore) Save(states []State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states = append([]State(nil), states...)
	return nil
}

func (m *memStore) set(states ...State) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states = append([]State(nil), states...)
}

func (m *memStore) snapshot() []State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]State(nil), m.states...)
}

func TestPersistenceRoundTrip(t *testing.T) {
	store := &memStore{}
	f1 := NewFake(testStart, WithStore(store))
	if err := f1.Register(Schedule{ID: "job", Every: 10 * time.Second}); err != nil {
		t.Fatal(err)
	}
	f1.Advance(10 * time.Second)

	saved := store.snapshot()
	if len(saved) != 1 {
		t.Fatalf("want 1 saved state, got %d", len(saved))
	}
	wantNext := testStart.Add(20 * time.Second)
	if !saved[0].NextAt.Equal(wantNext) {
		t.Fatalf("saved next = %v, want %v", saved[0].NextAt, wantNext)
	}

	// 新进程在 15 秒时启动，恢复后仍然等到 20 秒，而不是重新从现在+10 秒。
	f2 := NewFake(testStart.Add(15*time.Second), WithStore(store))
	if err := f2.Restore(); err != nil {
		t.Fatal(err)
	}
	views := f2.Next(0)
	if len(views) != 1 || !views[0].NextAt.Equal(wantNext) {
		t.Fatalf("restored next = %+v, want %v", views, wantNext)
	}

	// 启动时业务方会再注册一次同样的声明；不能把恢复的进度冲掉。
	if err := f2.Register(Schedule{ID: "job", Every: 10 * time.Second}); err != nil {
		t.Fatal(err)
	}
	views = f2.Next(0)
	if !views[0].NextAt.Equal(wantNext) {
		t.Fatalf("re-register reset progress: %v, want %v", views[0].NextAt, wantNext)
	}
	if got := f2.AdvanceTo(wantNext); len(got) != 1 {
		t.Fatalf("should fire at restored next, got %d", len(got))
	}
}

func TestRestorePeriodicSkipsMissed(t *testing.T) {
	store := &memStore{}
	store.set(State{
		Schedule: Schedule{ID: "job", Every: 10 * time.Second},
		NextAt:   testStart.Add(-time.Minute),
	})
	f := NewFake(testStart, WithStore(store))
	if err := f.Restore(); err != nil {
		t.Fatal(err)
	}
	views := f.Next(0)
	want := testStart.Add(10 * time.Second)
	if len(views) != 1 || !views[0].NextAt.Equal(want) {
		t.Fatalf("missed period should skip to now+every, got %+v", views)
	}
}

func TestUnregisterRemovesPersisted(t *testing.T) {
	store := &memStore{}
	f := NewFake(testStart, WithStore(store))
	if err := f.Register(Schedule{ID: "old", Every: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := f.Unregister("old"); err != nil {
		t.Fatal(err)
	}
	if views := f.Next(0); len(views) != 0 {
		t.Fatalf("unregistered schedule should be gone, got %d", len(views))
	}
	if saved := store.snapshot(); len(saved) != 0 {
		t.Fatalf("unregistered schedule should not persist, got %d", len(saved))
	}
}

func TestRestoreOneShotCatchesUp(t *testing.T) {
	store := &memStore{}
	store.set(State{
		Schedule: Schedule{ID: "once", At: testStart.Add(-5 * time.Second)},
		NextAt:   testStart.Add(-5 * time.Second),
	})
	f := NewFake(testStart, WithStore(store))
	if err := f.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := f.Advance(0); len(got) != 1 {
		t.Fatalf("missed one-shot should fire now, got %d", len(got))
	}
}
