package psyche

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/forum"
)

func sampleBrowseResult() *forum.BrowseResult {
	topic := forum.Topic{TopicID: "t_aaaaaaaa", Title: "新话题", Status: "open", ReplyCount: 2, LastSeq: 12, IsSelf: true}
	return &forum.BrowseResult{
		SinceSeq:   0,
		NextSeq:    12,
		Topics:     []forum.Topic{topic},
		OwnUpdates: []forum.Topic{topic},
		FetchedAt:  time.Now(),
	}
}

func TestBrowseForumRecordsWithoutLocalInjection(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return sampleBrowseResult(), nil
	})

	visit, err := w.BrowseForum(context.Background())
	if err != nil {
		t.Fatalf("BrowseForum: %v", err)
	}
	if visit == nil || len(visit.Topics) != 1 {
		t.Fatalf("unexpected visit: %+v", visit)
	}

	acts, err := st.Acts(5)
	if err != nil || len(acts) == 0 {
		t.Fatalf("expected forum act, n=%d err=%v", len(acts), err)
	}
	if acts[0].Activity != "forum" || !acts[0].OK || !strings.Contains(acts[0].Result, `"origin":"psyche"`) {
		t.Fatalf("unexpected act: %+v", acts[0])
	}
	if !strings.Contains(acts[0].Result, `"own_updates":1`) || !strings.Contains(acts[0].Result, `"own_topic_ids":["t_aaaaaaaa"]`) {
		t.Fatalf("act should carry own_updates: %+v", acts[0])
	}
	if !strings.Contains(acts[0].Result, "新话题") {
		t.Fatalf("act should contain what she saw: %+v", acts[0])
	}
	if cur := st.Current(); cur.RecentKind != "forum" {
		t.Fatalf("expected recent forum activity, got %+v", cur)
	}
	thoughts, _ := st.Thoughts(10)
	found := false
	for _, thought := range thoughts {
		if thought.Kind == "activity_done" && strings.Contains(thought.Content, "论坛") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected activity_done thought: %+v", thoughts)
	}
}

func TestRecordForumVisitForLocalChat(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}

	if err := w.RecordForumVisit(context.Background(), sampleBrowseResult(), "local_chat"); err != nil {
		t.Fatalf("RecordForumVisit: %v", err)
	}
	acts, err := st.Acts(5)
	if err != nil || len(acts) == 0 {
		t.Fatalf("expected act, n=%d err=%v", len(acts), err)
	}
	if acts[0].Activity != "forum" || acts[0].Target != "forum" || !strings.Contains(acts[0].Result, `"origin":"local_chat"`) {
		t.Fatalf("unexpected local act: %+v", acts[0])
	}
	if !strings.Contains(acts[0].Result, `"own_updates":1`) {
		t.Fatalf("local act should carry own_updates: %+v", acts[0])
	}
	if cur := st.Current(); cur.IsActive() {
		t.Fatalf("local record must not start an activity: %+v", cur)
	}
	thoughts, _ := st.Thoughts(10)
	found := false
	for _, thought := range thoughts {
		if thought.Kind == "activity_done" && strings.Contains(thought.Content, "论坛") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected local forum thought: %+v", thoughts)
	}

	// 没有新话题时不应写空记录。
	before, _ := st.Acts(5)
	if err := w.RecordForumVisit(context.Background(), &forum.BrowseResult{}, "local_chat"); err != nil {
		t.Fatalf("empty RecordForumVisit: %v", err)
	}
	after, _ := st.Acts(5)
	if len(after) != len(before) {
		t.Fatalf("empty visit should not create act: before=%d after=%d", len(before), len(after))
	}
}

func TestBrowseForumSatisfiesDrives(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	if err := st.SaveDrives(0.5, 0.6, 0.6, 0.6, 0.5, now.Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return sampleBrowseResult(), nil
	})

	if _, err := w.BrowseForum(context.Background()); err != nil {
		t.Fatalf("BrowseForum: %v", err)
	}
	cur := st.Current()
	if cur.Boredom >= 0.6 || cur.Curiosity >= 0.6 {
		t.Fatalf("逛完论坛应回落无聊/好奇，got boredom=%f curiosity=%f", cur.Boredom, cur.Curiosity)
	}
	if cur.Social >= 0.6 {
		t.Fatalf("逛论坛应算轻量社交接触，got social=%f", cur.Social)
	}
	if cur.Energy >= 0.5 {
		t.Fatalf("逛论坛应消耗一点精力，got energy=%f", cur.Energy)
	}
}

func TestBrowseForumBusy(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, busy: true}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return sampleBrowseResult(), nil
	})
	if _, err := w.BrowseForum(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}
}

func TestBrowseForumReaderFailureIsRecorded(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return nil, errors.New("网络不通")
	})
	if _, err := w.BrowseForum(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	acts, _ := st.Acts(5)
	if len(acts) == 0 || acts[0].OK || acts[0].Activity != "forum" {
		t.Fatalf("expected failed forum act: %+v", acts)
	}
	if cur := st.Current(); cur.IsActive() {
		t.Fatalf("failed browse should not leave activity active: %+v", cur)
	}
}

// 退避（刚看过没多久）要可区分：调用方能拿到 BrowseBackoffError，且不会被记成失败。
func TestBrowseForumBackoffIsDistinguishable(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	w.SetForumReader(func(context.Context) (*forum.BrowseResult, error) {
		return nil, &forum.BrowseBackoffError{RetryIn: 30 * time.Second, Reason: "刚看过没多久。"}
	})
	visit, err := w.BrowseForum(context.Background())
	if visit != nil {
		t.Fatalf("backoff should not return a visit: %+v", visit)
	}
	var backoff *forum.BrowseBackoffError
	if !errors.As(err, &backoff) {
		t.Fatalf("expected BrowseBackoffError, got %v", err)
	}
	acts, _ := st.Acts(5)
	for _, act := range acts {
		if !act.OK {
			t.Fatalf("backoff must not be recorded as failure: %+v", act)
		}
	}
}

// 本地写成功后补记心灵：Target 与浏览保持一致，且不启动/打断活动。
func TestRecordForumWriteRecordsUnifiedTarget(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	if err := w.RecordForumWrite(context.Background(), "local_chat", "topic", "t_aaaaaaaa", "论坛发帖", "在论坛发起了话题《新话题》。"); err != nil {
		t.Fatalf("RecordForumWrite: %v", err)
	}
	acts, err := st.Acts(5)
	if err != nil || len(acts) == 0 {
		t.Fatalf("expected act, n=%d err=%v", len(acts), err)
	}
	if acts[0].Activity != "forum" || acts[0].Target != "forum" || !acts[0].OK {
		t.Fatalf("unexpected write act: %+v", acts[0])
	}
	if !strings.Contains(acts[0].Result, `"action":"topic"`) || !strings.Contains(acts[0].Result, `"origin":"local_chat"`) ||
		!strings.Contains(acts[0].Result, `"target":"t_aaaaaaaa"`) {
		t.Fatalf("write act should carry action/origin/target: %+v", acts[0])
	}
	if cur := st.Current(); cur.IsActive() {
		t.Fatalf("write record must not start an activity: %+v", cur)
	}
}
