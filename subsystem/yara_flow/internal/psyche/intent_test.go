package psyche

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/forum"
)

func TestIntentQueuePriorityAndDedupe(t *testing.T) {
	q := NewIntentQueue()
	low := &Intent{Domain: intentDomainLife, Reason: "low", DedupeKey: "low", Priority: 10}
	high := &Intent{Domain: intentDomainWork, Reason: "high", DedupeKey: "high", Priority: 80}
	if !q.Push(low) || !q.Push(high) {
		t.Fatal("first push should succeed")
	}
	if q.Push(&Intent{Domain: intentDomainLife, Reason: "dup", DedupeKey: "low", Priority: 99}) {
		t.Fatal("same dedupe key should be rejected while pending")
	}

	got := q.Pop()
	if got == nil || got.Reason != "high" {
		t.Fatalf("higher priority should pop first, got %+v", got)
	}
	got = q.Pop()
	if got == nil || got.Reason != "low" {
		t.Fatalf("lower priority should pop second, got %+v", got)
	}
	if q.Pop() != nil {
		t.Fatal("queue should be empty")
	}
}

func TestIntentQueueRequeueKeepsID(t *testing.T) {
	q := NewIntentQueue()
	it := &Intent{Domain: intentDomainLife, Reason: "retry", DedupeKey: "retry"}
	if !q.Push(it) {
		t.Fatal("push failed")
	}
	first := q.Pop()
	if first == nil {
		t.Fatal("pop failed")
	}
	id := first.ID
	q.Requeue(first)
	second := q.Pop()
	if second == nil || second.ID != id {
		t.Fatalf("requeue should keep id %d, got %+v", id, second)
	}
}

func TestIntentForActionForum(t *testing.T) {
	w := &Watcher{}
	it := w.intentForAction(&ThinkAction{Type: "forum"}, "", nil)
	if it == nil || it.Domain != intentDomainForum || it.DedupeKey != "forum" {
		t.Fatalf("forum action should route to forum domain, got %+v", it)
	}
	if it.Priority != intentPriorityForum {
		t.Fatalf("forum priority = %d, want %d", it.Priority, intentPriorityForum)
	}
}

func TestDrainIntentsRunsForum(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return &forum.BrowseResult{
			Topics: []forum.Topic{{
				TopicID: "t_aaaaaaaa",
				Title:   "新话题",
				Status:  "open",
			}},
		}, nil
	})

	it := &Intent{
		Domain:    intentDomainForum,
		Reason:    "think:forum",
		DedupeKey: "forum",
		Priority:  intentPriorityForum,
		Action:    &ThinkAction{Type: "forum"},
	}
	if !w.enqueueIntent(it) {
		t.Fatal("enqueue failed")
	}
	w.drainIntents()

	acts, err := st.Acts(5)
	if err != nil || len(acts) == 0 {
		t.Fatalf("expected forum act, n=%d err=%v", len(acts), err)
	}
	if acts[0].Activity != "forum" || !acts[0].OK {
		t.Fatalf("unexpected act: %+v", acts[0])
	}
	results := w.IntentResults()
	if len(results) != 1 || !results[0].OK || results[0].Domain != intentDomainForum {
		t.Fatalf("unexpected result card: %+v", results)
	}
	if left := w.IntentSnapshot(); len(left) != 0 {
		t.Fatalf("queue should be empty after run, got %+v", left)
	}
}

func TestDrainIntentsForumFailureIsNotOK(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return nil, errors.New("论坛暂时打不开")
	})
	it := &Intent{
		Domain:    intentDomainForum,
		Reason:    "think:forum",
		DedupeKey: "forum",
		Priority:  intentPriorityForum,
		Action:    &ThinkAction{Type: "forum"},
	}
	if !w.enqueueIntent(it) {
		t.Fatal("enqueue failed")
	}
	w.drainIntents()

	results := w.IntentResults()
	if len(results) != 1 || results[0].OK {
		t.Fatalf("failed forum should not be reported as OK, got %+v", results)
	}
	if results[0].Summary != "" {
		t.Fatalf("failed intent should not carry a success summary, got %+v", results[0])
	}
}

func TestDrainIntentsDropsExpired(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	it := &Intent{
		Domain:    intentDomainForum,
		Reason:    "think:forum",
		DedupeKey: "forum",
		Priority:  intentPriorityForum,
		Action:    &ThinkAction{Type: "forum"},
		CreatedAt: time.Now().Add(-time.Hour),
	}
	if !w.enqueueIntent(it) {
		t.Fatal("enqueue failed")
	}

	w.drainIntents()

	results := w.IntentResults()
	if len(results) != 1 || !strings.Contains(results[0].Blocked, "过时") {
		t.Fatalf("expired intent should be dropped with a reason, got %+v", results)
	}
	if left := w.IntentSnapshot(); len(left) != 0 {
		t.Fatalf("expired intent should leave the queue, got %+v", left)
	}
}

func TestIntentSnapshotIsJSONSerializable(t *testing.T) {
	w := &Watcher{}
	if !w.enqueueIntent(&Intent{
		Domain:    intentDomainLife,
		Reason:    "test",
		DedupeKey: "test",
		Priority:  intentPriorityAction,
		Action:    &ThinkAction{Type: "forum"},
		OnSuccess: func() {},
	}) {
		t.Fatal("enqueue failed")
	}
	raw, err := json.Marshal(w.IntentSnapshot())
	if err != nil {
		t.Fatalf("snapshot should be JSON serializable: %v", err)
	}
	if !strings.Contains(string(raw), `"domain":"life"`) {
		t.Fatalf("unexpected snapshot json: %s", raw)
	}
	if strings.Contains(string(raw), "OnSuccess") {
		t.Fatalf("callback should not be serialized: %s", raw)
	}
}

func TestIntentForActionCarriesShareGroup(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.AddStimulus(Stimulus{
		Kind:    "bilibili_link",
		RefID:   "BV1xx411c7mD",
		URL:     "https://www.bilibili.com/video/BV1xx411c7mD",
		GroupID: "g1",
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	it := w.intentForAction(&ThinkAction{Type: "bilibili", Mode: "specified", Target: "BV1xx411c7mD"}, "", nil)
	if it == nil || it.ShareGroup != "g1" {
		t.Fatalf("group link should carry share group, got %+v", it)
	}
}

func TestEnqueueShareIntentAfterWatch(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.BeginActivity("bilibili", "测试视频", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishActivity("bilibili", "测试视频", "这是视频摘要", "这是感受"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.enqueueShareIntent(&Intent{
		Action:     &ThinkAction{Type: "bilibili", Mode: "specified", Target: "BV1xx411c7mD"},
		ShareGroup: "g1",
	})

	q := w.IntentSnapshot()
	if len(q) != 1 {
		t.Fatalf("expected one share intent, got %+v", q)
	}
	if q[0].Domain != intentDomainSocial || q[0].SourceGroup != "g1" {
		t.Fatalf("unexpected share intent: %+v", q[0])
	}
	if !strings.Contains(q[0].Topic, "测试视频") || !strings.Contains(q[0].Topic, "这是视频摘要") {
		t.Fatalf("share topic should carry the watched content, got %q", q[0].Topic)
	}
}

func TestIntentQueueCapacityDropsLowest(t *testing.T) {
	q := NewIntentQueue()
	q.capacity = 3
	if !q.Push(&Intent{Domain: intentDomainLife, Reason: "p1", DedupeKey: "a", Priority: 10}) ||
		!q.Push(&Intent{Domain: intentDomainLife, Reason: "p2", DedupeKey: "b", Priority: 20}) ||
		!q.Push(&Intent{Domain: intentDomainLife, Reason: "p3", DedupeKey: "c", Priority: 30}) {
		t.Fatal("first three pushes should succeed")
	}
	if q.Push(&Intent{Domain: intentDomainLife, Reason: "p0", DedupeKey: "d", Priority: 5}) {
		t.Fatal("lowest priority should be rejected when full")
	}
	if !q.Push(&Intent{Domain: intentDomainLife, Reason: "p99", DedupeKey: "e", Priority: 99}) {
		t.Fatal("higher priority should evict the lowest")
	}
	snap := q.Snapshot()
	if len(snap) != 3 {
		t.Fatalf("queue should stay at capacity, got %+v", snap)
	}
	for _, it := range snap {
		if it.Reason == "p1" {
			t.Fatalf("lowest priority should be evicted, got %+v", snap)
		}
	}
}

func TestDrainIntentsStopsDeepChain(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return &forum.BrowseResult{}, nil
	})
	it := &Intent{
		Domain:    intentDomainForum,
		Reason:    "too_deep",
		DedupeKey: "too_deep",
		Priority:  intentPriorityForum,
		Depth:     maxIntentDepth + 1,
		Action:    &ThinkAction{Type: "forum"},
	}
	if !w.enqueueIntent(it) {
		t.Fatal("enqueue failed")
	}
	w.drainIntents()

	results := w.IntentResults()
	if len(results) != 1 || !strings.Contains(results[0].Blocked, "好几层") {
		t.Fatalf("deep chain should be stopped, got %+v", results)
	}
	if left := w.IntentSnapshot(); len(left) != 0 {
		t.Fatalf("deep chain should leave the queue, got %+v", left)
	}
}

func TestDispatchContextShowsLastResultAndQueue(t *testing.T) {
	w := &Watcher{}
	w.recordIntentResult(IntentResult{
		Domain:  intentDomainForum,
		Reason:  "think:forum",
		Blocked: "论坛暂时打不开",
		At:      time.Now(),
	})
	if !w.enqueueIntent(&Intent{
		Domain:    intentDomainLife,
		Reason:    "think:bilibili",
		DedupeKey: "bilibili:random",
		Priority:  intentPriorityAction,
		Action:    &ThinkAction{Type: "bilibili", Mode: "random"},
	}) {
		t.Fatal("enqueue failed")
	}

	got := w.dispatchContext()
	if !strings.Contains(got, "上一轮调度") || !strings.Contains(got, "没成") {
		t.Fatalf("dispatch context should carry last result: %s", got)
	}
	if !strings.Contains(got, "正在排队") || !strings.Contains(got, "bilibili") {
		t.Fatalf("dispatch context should carry queue: %s", got)
	}
}

func TestDrainIntentsWaitsWhileSleeping(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.5, 0.5, 0.5, 0.5, now.Unix(), true, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	if !w.enqueueIntent(&Intent{
		Domain:    intentDomainForum,
		Reason:    "think:forum",
		DedupeKey: "forum",
		Priority:  intentPriorityForum,
		Action:    &ThinkAction{Type: "forum"},
	}) {
		t.Fatal("enqueue failed")
	}

	w.drainIntents()

	if left := w.IntentSnapshot(); len(left) != 1 {
		t.Fatalf("sleeping should requeue the intent, got %+v", left)
	}
	if got := w.IntentResults(); len(got) != 0 {
		t.Fatalf("sleeping should not produce a result card, got %+v", got)
	}
}
