package clock

import (
	"context"
	"testing"
	"time"
)

func TestHubRoutesByID(t *testing.T) {
	hub := NewHub()
	var got []string
	hub.Subscribe("a", func(t Tick) { got = append(got, "a:"+t.ID) })
	hub.Subscribe("b", func(t Tick) { got = append(got, "b:"+t.ID) })

	_ = hub.Emit(context.Background(), Tick{ID: "a"})
	if len(got) != 1 || got[0] != "a:a" {
		t.Fatalf("want [a:a], got %v", got)
	}
}

func TestHubSubscribeAll(t *testing.T) {
	hub := NewHub()
	var seen []string
	hub.SubscribeAll(func(t Tick) { seen = append(seen, t.ID) })

	_ = hub.Emit(context.Background(), Tick{ID: "x"})
	_ = hub.Emit(context.Background(), Tick{ID: "y"})
	if len(seen) != 2 || seen[0] != "x" || seen[1] != "y" {
		t.Fatalf("want [x y], got %v", seen)
	}
}

func TestHubRecoversPanic(t *testing.T) {
	hub := NewHub()
	called := false
	hub.Subscribe("x", func(Tick) { panic("boom") })
	hub.Subscribe("x", func(Tick) { called = true })

	err := hub.Emit(context.Background(), Tick{ID: "x"})
	if err == nil {
		t.Fatal("want an error from the panicking handler")
	}
	if !called {
		t.Fatal("the second handler should still run")
	}
}

func TestHubUnsubscribe(t *testing.T) {
	hub := NewHub()
	count := 0
	cancel := hub.Subscribe("x", func(Tick) { count++ })
	_ = hub.Emit(context.Background(), Tick{ID: "x"})
	cancel()
	_ = hub.Emit(context.Background(), Tick{ID: "x"})
	if count != 1 {
		t.Fatalf("want 1 call after unsubscribe, got %d", count)
	}
}

func TestHubWithFakeClock(t *testing.T) {
	hub := NewHub()
	count := 0
	hub.Subscribe("job", func(Tick) { count++ })

	f := NewFake(testStart, WithSink(hub))
	if err := f.Register(Schedule{ID: "job", Every: time.Second}); err != nil {
		t.Fatal(err)
	}
	f.Advance(time.Second)
	if count != 1 {
		t.Fatalf("want 1 tick, got %d", count)
	}
}
