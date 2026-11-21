package psyche

import (
	"strings"
	"testing"
	"time"
)

func TestWishRoundRespectsIntervalAndDailyCap(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "把修包工具写完", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, wishAutoAdvance: true}
	// 固定到当天上午，避免晚上跑测试时 now+2h 跨到第二天、日上限自然失效。
	realNow := time.Now()
	now := time.Date(realNow.Year(), realNow.Month(), realNow.Day(), 10, 0, 0, 0, realNow.Location())

	if got := w.nextWishRoundCandidate(now); got == nil || got.ID != wid {
		t.Fatalf("空闲时应该推进这个愿望: %+v", got)
	}
	if err := st.MarkWishRound(wid, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if w.nextWishRoundCandidate(now.Add(10*time.Minute)) != nil {
		t.Fatal("间隔没到不该开下一轮")
	}
	if w.nextWishRoundCandidate(now.Add(wishRoundInterval+time.Minute)) == nil {
		t.Fatal("到点且闲着时应开下一轮")
	}

	for i := 0; i < wishRoundsPerDay; i++ {
		if _, err := st.CreateTask(&WorkTask{
			Origin: TaskOriginPsyche, WishID: wid, Status: TaskDone, Goal: "推进一轮",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if w.nextWishRoundCandidate(now.Add(2*time.Hour)) != nil {
		t.Fatal("当天轮数用完后不该继续推进")
	}
}

func TestWishRoundStopsAtMaxRoundsAndSwitch(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "一次就够的愿望", Status: "active", MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, wishAutoAdvance: true}
	if err := st.MarkWishRound(wid, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if w.nextWishRoundCandidate(time.Now().Add(2*time.Hour)) != nil {
		t.Fatal("轮次用满后不该再推进")
	}
	// 轮次用满要明确标成 blocked，别挂在 active 里等一个永远不会来的下一轮。
	w.driveWishRound(time.Now())
	exhausted, err := st.WishByID(wid)
	if err != nil || exhausted == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	if exhausted.Status != "blocked" || !strings.Contains(exhausted.BlockedReason, "轮次") {
		t.Fatalf("轮次用满应标 blocked，实际 status=%s reason=%q", exhausted.Status, exhausted.BlockedReason)
	}

	other, err := st.AddWish(Wish{Title: "开关测试", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	w.wishAutoAdvance = false
	if got := w.nextWishRoundCandidate(time.Now()); got != nil && got.ID == other {
		t.Fatal("开关关闭时不该推进")
	}
}

func TestDriveWishRoundQueuesOneIntent(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.AddWish(Wish{Title: "把修包工具写完", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, wishAutoAdvance: true}

	w.driveWishRound(time.Now())
	if n := w.ensureIntentQueue().Len(); n != 1 {
		t.Fatalf("应排入一个工作意图，实际 %d", n)
	}
	// 同一个愿望还在队列里时，下一次心跳不再重复排队。
	w.driveWishRound(time.Now())
	if n := w.ensureIntentQueue().Len(); n != 1 {
		t.Fatalf("同一愿望不该重复排队，实际 %d", n)
	}
}

func TestWishWritebackDoneClosesActiveWish(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "写档案"})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.updateWishFromTask(&WorkTask{WishID: wid}, &LifeTask{Verdict: "done", Deliverable: "life/notes/a.md"}, nil)
	got, err := st.WishByID(wid)
	if err != nil || got == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	if got.Status != "done" {
		t.Fatalf("done 应把 active 愿望收尾，实际 %s", got.Status)
	}
	if !strings.Contains(got.Progress, "已写到") {
		t.Fatalf("进度应写清落点，实际 %q", got.Progress)
	}
}

func TestWishWritebackPartialKeepsActiveAndClearsBlocker(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "写档案"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.NoteWishBlocker(wid, "缺素材"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.updateWishFromTask(&WorkTask{WishID: wid}, &LifeTask{Verdict: "partial", Missing: []string{"第二节"}}, nil)
	got, err := st.WishByID(wid)
	if err != nil || got == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	if got.Status != "active" {
		t.Fatalf("partial 后愿望应继续 active，实际 %s", got.Status)
	}
	if got.BlockerRounds != 0 {
		t.Fatalf("有进展应清掉阻塞计数，实际 %d", got.BlockerRounds)
	}
	if !strings.Contains(got.Progress, "第二节") {
		t.Fatalf("进度应记下还缺什么，实际 %q", got.Progress)
	}
}

func TestWishWritebackBlocksAfterThreeSameReasons(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "写档案"})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	blocked := &LifeTask{Verdict: "blocked", NextHint: "缺委托人给的素材"}

	w.updateWishFromTask(&WorkTask{WishID: wid}, blocked, nil)
	w.updateWishFromTask(&WorkTask{WishID: wid}, blocked, nil)
	got, err := st.WishByID(wid)
	if err != nil || got == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	if got.Status != "active" || got.BlockerRounds != 2 {
		t.Fatalf("连续两轮卡住还不该停下：status=%s rounds=%d", got.Status, got.BlockerRounds)
	}

	// 换个原因：重新从 1 开始计数。
	w.updateWishFromTask(&WorkTask{WishID: wid}, &LifeTask{Verdict: "blocked", NextHint: "网络连不上"}, nil)
	got, _ = st.WishByID(wid)
	if got.BlockerRounds != 1 || got.Status != "active" {
		t.Fatalf("原因变了应重新计数：status=%s rounds=%d", got.Status, got.BlockerRounds)
	}

	w.updateWishFromTask(&WorkTask{WishID: wid}, &LifeTask{Verdict: "blocked", NextHint: "网络连不上"}, nil)
	w.updateWishFromTask(&WorkTask{WishID: wid}, &LifeTask{Verdict: "blocked", NextHint: "网络连不上"}, nil)
	got, _ = st.WishByID(wid)
	if got.Status != "blocked" || got.BlockerRounds != wishBlockedAfterRounds {
		t.Fatalf("同一原因连续 %d 轮应停下：status=%s rounds=%d", wishBlockedAfterRounds, got.Status, got.BlockerRounds)
	}
}
