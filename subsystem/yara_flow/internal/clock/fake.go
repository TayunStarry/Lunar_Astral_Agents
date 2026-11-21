package clock

import (
	"context"
	"sync"
	"time"
)

// Fake 是手工推进的调度器，测试专用。
//
// 它不启动 goroutine，也不读真实时间；调用 Advance 才会派发。
// 同一个 Fake 不要并发使用。
type Fake struct {
	eng *engine
	mu  sync.Mutex
	now time.Time
}

// NewFake 从指定时间开始创建一个假时钟。
func NewFake(start time.Time, opts ...Option) *Fake {
	d := New(opts...).(*dispatcher)
	f := &Fake{eng: d.engine, now: start}
	d.engine.nowFn = func() time.Time { return f.Now() }
	return f
}

// Now 返回假时钟当前时间。
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Advance 把时间往前推 d，并派发所有到期项。
func (f *Fake) Advance(d time.Duration) []Tick {
	if d < 0 {
		d = 0
	}
	f.mu.Lock()
	f.now = f.now.Add(d)
	now := f.now
	f.mu.Unlock()
	return f.eng.fireDue(context.Background(), now)
}

// AdvanceTo 推进到指定时间（不允许回拨）。
func (f *Fake) AdvanceTo(t time.Time) []Tick {
	f.mu.Lock()
	if t.Before(f.now) {
		t = f.now
	}
	f.now = t
	now := f.now
	f.mu.Unlock()
	return f.eng.fireDue(context.Background(), now)
}

// Run 让 Fake 满足 Dispatcher 接口；它只等 ctx 结束，不自动推进时间。
func (f *Fake) Run(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (f *Fake) Register(s ...Schedule) error { return f.eng.register(s...) }
func (f *Fake) Unregister(id string) error   { return f.eng.unregister(id) }
func (f *Fake) Pause(id string) error        { return f.eng.pause(id) }
func (f *Fake) Resume(id string) error       { return f.eng.resume(id) }
func (f *Fake) Next(limit int) []View        { return f.eng.next(limit) }
func (f *Fake) Recent(limit int) []Tick      { return f.eng.recentTicks(limit) }
func (f *Fake) Restore() error               { return f.eng.restore() }
