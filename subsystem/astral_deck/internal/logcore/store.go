// Package logcore is the standalone log model behind Astral Deck.
package logcore

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

// Store is a concurrency-safe append-only event store with a monotonic cursor.
// The demo/embedded gateway uses it directly; network clients reach the same
// semantics through deck/v1.
type Store struct {
	mu     sync.RWMutex
	events []contract.LogEvent
	byID   map[string]int
	seq    uint64
	idSeq  uint64
	disk   *diskPersistence
}

func NewStore() *Store {
	return &Store{byID: make(map[string]int)}
}

// Append assigns seq/id/schema if absent and returns the stored event.
func (s *Store) Append(ev contract.LogEvent) contract.LogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := s.appendEventLocked(ev)
	if s.disk != nil {
		// Runtime size-cap retention drops old disk segments while memory keeps
		// the current session. Record one persisted gap notice (bounded to
		// avoid a self-sustaining loop under extremely small caps).
		for i := 0; i < 2; i++ {
			segs, events, earliest := s.disk.takePendingGap()
			if segs == 0 && events == 0 {
				break
			}
			msg := fmt.Sprintf("磁盘日志已按容量上限清理：%d 段 / %d 条最旧事件已移除", segs, events)
			if earliest > 0 {
				msg += fmt.Sprintf("，磁盘最早可用 seq #%d", earliest)
			}
			msg += "；本次会话内存仍可查询这些事件，重启后仅回放保留段"
			s.appendEventLocked(contract.LogEvent{
				Level:           contract.LevelWarn,
				Kind:            "state",
				Code:            "LOG_GAP_DETECTED",
				Component:       "logcore/disk",
				Message:         msg,
				Outcome:         "degraded",
				Important:       true,
				ImportantReason: "历史日志缺口",
				Attrs: map[string]any{
					"dropped_segments": segs,
					"dropped_events":   events,
					"earliest_seq":     earliest,
					"max_bytes":        s.disk.maxBytes,
					"dir":              s.disk.dir,
				},
			})
		}
		// Drops caused by writing the gap notices themselves must not spawn
		// another round of notices; the next user append reports any fresh gap.
		s.disk.takePendingGap()
	}
	return stored
}

func (s *Store) appendEventLocked(ev contract.LogEvent) contract.LogEvent {
	if ev.Schema == "" {
		ev.Schema = "log/v1"
	}
	s.seq++
	s.idSeq++
	ev.Seq = s.seq
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("evt-%06d", s.idSeq)
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if ev.Level == "" {
		ev.Level = contract.LevelInfo
	}
	if ev.Payload != "" && ev.PayloadLines == 0 {
		ev.PayloadLines = strings.Count(ev.Payload, "\n") + 1
	}
	ev = ev.Clone()
	s.byID[ev.ID] = len(s.events)
	s.events = append(s.events, ev)
	if s.disk != nil {
		s.disk.appendLocked(ev, s.disk.now())
	}
	return ev.Clone()
}

// Load appends pre-built events in sequence order.
func (s *Store) Load(events []contract.LogEvent) {
	for _, ev := range events {
		ev.Seq = 0
		s.Append(ev)
	}
}

func (s *Store) LatestSeq() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.events)
}

func (s *Store) Get(id string) (contract.LogEvent, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx, ok := s.byID[id]
	if !ok {
		return contract.LogEvent{}, false
	}
	return s.events[idx].Clone(), true
}

// QueryAll returns every matching event in ascending sequence order.
func (s *Store) QueryAll(q contract.LogQuery) []contract.LogEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.matchLocked(q)
}

func (s *Store) matchLocked(q contract.LogQuery) []contract.LogEvent {
	out := make([]contract.LogEvent, 0, len(s.events))
	for _, ev := range s.events {
		if q.Matches(ev) {
			out = append(out, ev.Clone())
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// Query returns counts and histogram over ALL matches while paging only Items.
func (s *Store) Query(q contract.LogQuery) contract.LogQueryResult {
	s.mu.RLock()
	defer s.mu.RUnlock()
	all := s.matchLocked(q)
	total := len(all)
	limit := q.Limit
	if limit == 0 {
		limit = 200
	}
	if limit < 0 {
		limit = total
	}
	start, end := q.Offset, q.Offset+limit
	if q.Tail {
		start = total - limit - q.Offset
		if start < 0 {
			start = 0
		}
		end = start + limit
	}
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	if end < start {
		end = start
	}
	items := make([]contract.LogEvent, 0, end-start)
	for _, ev := range all[start:end] {
		items = append(items, ev.Clone())
	}
	hasMore := false
	if q.Tail {
		hasMore = start > 0
	} else {
		hasMore = end < total
	}
	res := contract.LogQueryResult{
		Items:   items,
		Total:   total,
		Loaded:  len(items),
		HasMore: hasMore,
		Counts:  levelCounts(all),
		Buckets: histogram(all, q, 24),
		Query:   q,
	}
	return res
}

func levelCounts(events []contract.LogEvent) map[string]int {
	counts := map[string]int{"important": 0}
	for _, ev := range events {
		counts[strings.ToUpper(ev.Level)]++
		if ev.Important {
			counts["important"]++
		}
	}
	return counts
}

func histogram(events []contract.LogEvent, q contract.LogQuery, n int) []contract.LogBucket {
	if len(events) == 0 || n <= 0 {
		return nil
	}
	start, end := events[0].Timestamp, events[len(events)-1].Timestamp
	if q.Since != nil {
		start = *q.Since
	}
	if q.Until != nil {
		end = *q.Until
	}
	if end.Before(start) {
		start, end = end, start
	}
	span := end.Sub(start)
	if span < time.Second {
		span = time.Second
		end = start.Add(span)
	}
	step := span / time.Duration(n)
	if step < time.Millisecond {
		step = time.Millisecond
	}
	buckets := make([]contract.LogBucket, n)
	for i := range buckets {
		buckets[i].Start = start.Add(time.Duration(i) * step)
	}
	for _, ev := range events {
		idx := int(ev.Timestamp.Sub(start) / step)
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		b := &buckets[idx]
		b.Total++
		switch strings.ToUpper(ev.Level) {
		case contract.LevelWarn:
			b.Warn++
		case contract.LevelError, contract.LevelFatal:
			b.Error++
		}
		if ev.Important {
			b.Important++
		}
	}
	return buckets
}
