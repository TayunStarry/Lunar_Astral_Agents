package clock

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
)

// Handler 是 Tick 的消费函数。
type Handler func(Tick)

// Hub 把同一个时钟的 Tick 分发给不同能力。
//
// clock 只认识"一条 Schedule 到期了"，Hub 负责把它交给关心这条 ID 的人。
// 每个 handler 都会被 recover 包住：一个能力 panic 不能带走整个时钟。
type Hub struct {
	mu   sync.RWMutex
	byID map[string][]*subscription
	all  []*subscription
}

type subscription struct {
	id        string
	fn        Handler
	cancelled atomic.Bool
}

// NewHub 创建分发器。
func NewHub() *Hub {
	return &Hub{byID: make(map[string][]*subscription)}
}

// Subscribe 订阅某条 Schedule 的 Tick，返回取消函数。
func (h *Hub) Subscribe(id string, fn Handler) func() {
	if fn == nil {
		return func() {}
	}
	s := &subscription{id: id, fn: fn}
	h.mu.Lock()
	h.byID[id] = append(h.byID[id], s)
	h.mu.Unlock()
	return func() { s.cancelled.Store(true) }
}

// SubscribeAll 订阅所有 Tick，主要给日志和影子对比用。
func (h *Hub) SubscribeAll(fn Handler) func() {
	if fn == nil {
		return func() {}
	}
	s := &subscription{fn: fn}
	h.mu.Lock()
	h.all = append(h.all, s)
	h.mu.Unlock()
	return func() { s.cancelled.Store(true) }
}

// Emit 实现 Sink。先发给按 ID 订阅的人，再发给全局订阅的人。
func (h *Hub) Emit(_ context.Context, t Tick) error {
	h.mu.RLock()
	specific := append([]*subscription(nil), h.byID[t.ID]...)
	all := append([]*subscription(nil), h.all...)
	h.mu.RUnlock()

	var firstErr error
	deliver := func(s *subscription) {
		if s.cancelled.Load() {
			return
		}
		if err := callHandler(s.fn, t); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, s := range specific {
		deliver(s)
	}
	for _, s := range all {
		deliver(s)
	}
	return firstErr
}

func callHandler(fn Handler, t Tick) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("clock: tick handler panic on %s: %v", t.ID, r)
		}
	}()
	fn(t)
	return nil
}
