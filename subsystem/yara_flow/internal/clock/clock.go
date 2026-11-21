// Package clock 是全项目唯一的定时派发器。
//
// 它只做三件事：到点、记账、叫人。
// 不执行业务，不 import 任何业务包，也不判断"该不该做"。
//
// 一条 Schedule 只描述"什么时候"：
//   - 周期（Every）或一次性（At）
//   - 到期后通知谁（Scope）、为什么（Reason）
//
// 每日次数、最小间隔、免打扰、优先级这些都属于业务策略，
// 放在能力自己那一层判断。clock 只负责准时把 tick 送到。
//
// 设计约束见 docs/specs/unified-architecture/TARGET.md §3。
package clock

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Class 决定这条调度属于哪一类。
type Class int

const (
	// Business 会改变"她说什么/做什么"，Tick 应当落到事件日志。
	Business Class = iota
	// Maintenance 只影响系统健康（日志轮转、指标、清理、热加载）。
	Maintenance
)

func (c Class) String() string {
	switch c {
	case Business:
		return "business"
	case Maintenance:
		return "maintenance"
	default:
		return "unknown"
	}
}

// Schedule 是一条"什么时候该动"的声明。
//
// Every > 0 表示周期任务；Every == 0 表示一次性任务，此时 At 必填。
// 它不包含任何配额或优先级：clock 不做"该不该"，只做"到没到"。
type Schedule struct {
	// ID 在全局唯一，例如 "psyche.heartbeat"、"group:123.gc"。
	ID string `json:"id"`
	// Scope 是被叫醒的对象，例如 "psyche"、"group:123456"、"session:local"。
	Scope string `json:"scope"`
	// Class 决定 Tick 走哪条路。
	Class Class `json:"class"`
	// Every 是周期；0 表示一次性。
	Every time.Duration `json:"every_ns"`
	// At 是一次性任务的执行时间。
	At time.Time `json:"at"`
	// Reason 会原样出现在 Tick 里，例如 "think"、"learn:test_first"。
	Reason string `json:"reason,omitempty"`
}

// Tick 是一次到期通知。
type Tick struct {
	ID      string
	Scope   string
	Class   Class
	Reason  string
	DueAt   time.Time
	FiredAt time.Time
}

// Sink 接收 Tick。
//
// Emit 必须快速返回：clock 是单 goroutine 串行派发的，
// 阻塞的 Sink 会拖住所有能力。需要耗时处理的消费方应自行投递到队列。
type Sink interface {
	Emit(ctx context.Context, t Tick) error
}

// NopSink 丢弃所有 Tick。
type NopSink struct{}

func (NopSink) Emit(context.Context, Tick) error { return nil }

// View 是给页面/排障用的只读视图。
type View struct {
	Schedule
	NextAt    time.Time
	Paused    bool
	LastFired time.Time
}

// Dispatcher 是 clock 的对外接口。
type Dispatcher interface {
	Register(s ...Schedule) error
	Unregister(id string) error
	Pause(id string) error
	Resume(id string) error
	Next(limit int) []View
	Recent(limit int) []Tick
	Restore() error
	Run(ctx context.Context) error
}

// 错误。
var (
	ErrInvalidSchedule = errors.New("clock: invalid schedule")
	ErrNotFound        = errors.New("clock: schedule not found")
	ErrAlreadyRunning  = errors.New("clock: dispatcher already running")
)

// Option 配置调度器。
type Option func(*dispatcher)

// WithSink 设置 Tick 接收器。
func WithSink(s Sink) Option {
	return func(d *dispatcher) {
		if s != nil {
			d.engine.sink = s
		}
	}
}

// WithTickInterval 设置真实调度器的最长睡眠时间，默认 1 分钟。
//
// 调度器会睡到"下一条到期时间"；这个值只是上限，用来定期重新看表，
// 避免系统时间被改动后长时间不醒。它不影响 Schedule 的精度。
func WithTickInterval(interval time.Duration) Option {
	return func(d *dispatcher) {
		if interval > 0 {
			d.interval = interval
		}
	}
}

// WithStore 设置持久化存储。没设置时 clock 只活在内存里。
func WithStore(s Store) Option {
	return func(d *dispatcher) {
		if s != nil {
			d.engine.store = s
		}
	}
}

// WithOnError 接收持久化等后台错误；不设置时静默。
func WithOnError(fn func(error)) Option {
	return func(d *dispatcher) {
		if fn != nil {
			d.engine.onErr = fn
		}
	}
}

// New 创建真实调度器。它不会自己启动，需要调用 Run。
func New(opts ...Option) Dispatcher {
	d := &dispatcher{
		engine:   newEngine(),
		interval: time.Minute,
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

type dispatcher struct {
	engine   *engine
	interval time.Duration
	running  atomic.Bool
}

func (d *dispatcher) Register(s ...Schedule) error { return d.engine.register(s...) }
func (d *dispatcher) Unregister(id string) error   { return d.engine.unregister(id) }
func (d *dispatcher) Pause(id string) error        { return d.engine.pause(id) }
func (d *dispatcher) Resume(id string) error       { return d.engine.resume(id) }
func (d *dispatcher) Next(limit int) []View        { return d.engine.next(limit) }
func (d *dispatcher) Recent(limit int) []Tick      { return d.engine.recentTicks(limit) }
func (d *dispatcher) Restore() error               { return d.engine.restore() }

// Run 是 clock 唯一的常驻循环。
//
// 它不轮询：算出下一条到期时间，睡到那一刻；最长睡 interval，
// 防止系统时间被改动后长时间不醒。注册/暂停/恢复会立刻把它叫醒。
func (d *dispatcher) Run(ctx context.Context) error {
	if !d.running.CompareAndSwap(false, true) {
		return ErrAlreadyRunning
	}
	defer d.running.Store(false)

	for {
		now := d.engine.nowFn()
		wait, has := d.engine.untilNext(now)
		if has && wait <= 0 {
			d.engine.fireDue(ctx, now)
			continue
		}
		if !has || wait > d.interval {
			wait = d.interval
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		case <-d.engine.wake:
			timer.Stop()
		}
		d.engine.fireDue(ctx, d.engine.nowFn())
	}
}

// ---------- engine ----------

type entry struct {
	sched  Schedule
	next   time.Time
	last   time.Time
	paused bool
}

type engine struct {
	mu        sync.Mutex
	entries   map[string]*entry
	sink      Sink
	nowFn     func() time.Time
	ticks     []Tick
	wake      chan struct{}
	store     Store
	onErr     func(error)
	persistMu sync.Mutex
}

const recentMax = 64

func newEngine() *engine {
	return &engine{
		entries: make(map[string]*entry),
		sink:    NopSink{},
		nowFn:   time.Now,
		wake:    make(chan struct{}, 1),
	}
}

// untilNext 返回距离下一条到期还有多久。没有可运行的调度时 has=false。
func (e *engine) untilNext(now time.Time) (time.Duration, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var best time.Time
	found := false
	for _, en := range e.entries {
		if en.paused {
			continue
		}
		if !found || en.next.Before(best) {
			best = en.next
			found = true
		}
	}
	if !found {
		return 0, false
	}
	return best.Sub(now), true
}

// signal 叫醒 Run，让它重新算下一次；不阻塞、不丢。
func (e *engine) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func normalize(s Schedule) (Schedule, error) {
	if s.ID == "" {
		return s, fmt.Errorf("%w: id is empty", ErrInvalidSchedule)
	}
	if s.Every < 0 {
		return s, fmt.Errorf("%w: %s has negative every", ErrInvalidSchedule, s.ID)
	}
	if s.Every == 0 && s.At.IsZero() {
		return s, fmt.Errorf("%w: %s needs every or at", ErrInvalidSchedule, s.ID)
	}
	if s.Every > 0 && !s.At.IsZero() {
		return s, fmt.Errorf("%w: %s has both every and at", ErrInvalidSchedule, s.ID)
	}
	return s, nil
}

func (e *engine) register(list ...Schedule) error {
	now := e.nowFn()
	e.mu.Lock()
	for _, raw := range list {
		s, err := normalize(raw)
		if err != nil {
			e.mu.Unlock()
			return err
		}
		// 重启后 Restore 先放入状态；同样的时间声明再注册时，
		// 保留已恢复的 next/last/paused，不把进度冲掉。
		if old, ok := e.entries[s.ID]; ok && sameTiming(old.sched, s) {
			old.sched = s
			continue
		}
		next := s.At
		if s.Every > 0 {
			next = now.Add(s.Every)
		}
		e.entries[s.ID] = &entry{sched: s, next: next}
	}
	e.signal()
	e.mu.Unlock()
	e.save()
	return nil
}

func (e *engine) unregister(id string) error {
	e.mu.Lock()
	_, ok := e.entries[id]
	if ok {
		delete(e.entries, id)
		e.signal()
	}
	e.mu.Unlock()
	if ok {
		e.save()
	}
	return nil
}

func (e *engine) pause(id string) error {
	e.mu.Lock()
	en, ok := e.entries[id]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	en.paused = true
	e.signal()
	e.mu.Unlock()
	e.save()
	return nil
}

func (e *engine) resume(id string) error {
	e.mu.Lock()
	en, ok := e.entries[id]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	en.paused = false
	now := e.nowFn()
	if en.sched.Every > 0 {
		en.next = now.Add(en.sched.Every)
	} else if en.next.Before(now) {
		en.next = now
	}
	e.signal()
	e.mu.Unlock()
	e.save()
	return nil
}

func (e *engine) next(limit int) []View {
	e.mu.Lock()
	defer e.mu.Unlock()

	views := make([]View, 0, len(e.entries))
	for _, en := range e.entries {
		views = append(views, View{
			Schedule:  en.sched,
			NextAt:    en.next,
			Paused:    en.paused,
			LastFired: en.last,
		})
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].NextAt.Equal(views[j].NextAt) {
			return views[i].ID < views[j].ID
		}
		return views[i].NextAt.Before(views[j].NextAt)
	})
	if limit > 0 && len(views) > limit {
		views = views[:limit]
	}
	return views
}

func (e *engine) recentTicks(limit int) []Tick {
	e.mu.Lock()
	defer e.mu.Unlock()
	if limit <= 0 || len(e.ticks) <= limit {
		return append([]Tick(nil), e.ticks...)
	}
	return append([]Tick(nil), e.ticks[len(e.ticks)-limit:]...)
}

// fireDue 找出所有到期项，按时间顺序发出 Tick。
//
// 先在锁内推进状态，再在锁外调用 Sink，避免消费方回调 clock 时死锁。
// 这里没有任何"该不该"的判断：到点就发，由消费方决定做不做。
func (e *engine) fireDue(ctx context.Context, now time.Time) []Tick {
	e.mu.Lock()
	due := make([]*entry, 0)
	for _, en := range e.entries {
		if en.paused || en.next.After(now) {
			continue
		}
		due = append(due, en)
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].next.Equal(due[j].next) {
			return due[i].next.Before(due[j].next)
		}
		return due[i].sched.ID < due[j].sched.ID
	})

	ticks := make([]Tick, 0, len(due))
	for _, en := range due {
		en.last = now
		ticks = append(ticks, Tick{
			ID:      en.sched.ID,
			Scope:   en.sched.Scope,
			Class:   en.sched.Class,
			Reason:  en.sched.Reason,
			DueAt:   en.next,
			FiredAt: now,
		})
		e.advanceAfterFire(en, now)
	}
	e.ticks = append(e.ticks, ticks...)
	if len(e.ticks) > recentMax {
		e.ticks = e.ticks[len(e.ticks)-recentMax:]
	}
	e.mu.Unlock()

	for _, t := range ticks {
		_ = e.sink.Emit(ctx, t)
	}
	e.save()
	return ticks
}

func (e *engine) advanceAfterFire(en *entry, now time.Time) {
	if en.sched.Every == 0 {
		delete(e.entries, en.sched.ID)
		return
	}
	next := en.next.Add(en.sched.Every)
	if !next.After(now) {
		// 落后太多时不补发，从现在重新计时，避免一次性雪崩。
		next = now.Add(en.sched.Every)
	}
	en.next = next
}

// ---------- 持久化 ----------

func sameTiming(a, b Schedule) bool {
	return a.Every == b.Every && a.At.Equal(b.At)
}

// restore 从 Store 读回调度表。
//
// 周期任务错过的不补发（避免重启后雪崩）；一次性任务错过了就尽快补。
func (e *engine) restore() error {
	if e.store == nil {
		return nil
	}
	states, err := e.store.Load()
	if err != nil {
		return err
	}
	now := e.nowFn()

	e.mu.Lock()
	var firstErr error
	for _, st := range states {
		s, err := normalize(st.Schedule)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		next := st.NextAt
		if s.Every > 0 {
			if next.IsZero() || !next.After(now) {
				next = now.Add(s.Every)
			}
		} else {
			if next.IsZero() {
				next = s.At
			}
			if next.Before(now) {
				next = now
			}
		}
		e.entries[s.ID] = &entry{
			sched:  s,
			next:   next,
			last:   st.LastFired,
			paused: st.Paused,
		}
	}
	e.signal()
	e.mu.Unlock()

	e.report(firstErr)
	return nil
}

// save 把当前调度表写回 Store。失败只上报，不影响调度。
func (e *engine) save() {
	if e.store == nil {
		return
	}
	e.persistMu.Lock()
	defer e.persistMu.Unlock()

	e.mu.Lock()
	states := make([]State, 0, len(e.entries))
	for _, en := range e.entries {
		states = append(states, State{
			Schedule:  en.sched,
			NextAt:    en.next,
			Paused:    en.paused,
			LastFired: en.last,
		})
	}
	e.mu.Unlock()

	if err := e.store.Save(states); err != nil {
		e.report(err)
	}
}

func (e *engine) report(err error) {
	if err != nil && e.onErr != nil {
		e.onErr(err)
	}
}
