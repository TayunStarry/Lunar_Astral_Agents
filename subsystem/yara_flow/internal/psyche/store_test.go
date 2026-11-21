package psyche

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/storage/migrate"

	_ "github.com/mattn/go-sqlite3"
)

func newTestStore(t *testing.T, enabled bool) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:?_busy_timeout=10000")
	if err != nil {
		t.Fatal(err)
	}
	// :memory: 每个连接都是一个独立空库；限制单连接，避免并发 goroutine 拿到没有表的连接。
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if err := migrate.Migrate(db); err != nil {
		t.Fatal(err)
	}
	st, err := NewStore(db, enabled, true)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStoreLifecycle(t *testing.T) {
	st := newTestStore(t, true)
	if !st.Current().Enabled {
		t.Fatal("default enabled should be true")
	}

	if err := st.BeginActivity("bilibili", "测试视频", 0); err != nil {
		t.Fatal(err)
	}
	cur := st.Current()
	if !cur.IsActive() || cur.ActivityTitle != "测试视频" {
		t.Fatalf("unexpected active state: %+v", cur)
	}

	if err := st.FinishActivity("bilibili", "测试视频", "总结内容", "一句话感受"); err != nil {
		t.Fatal(err)
	}
	cur = st.Current()
	if cur.IsActive() || cur.RecentTitle != "测试视频" || cur.RecentSummary != "总结内容" {
		t.Fatalf("unexpected finished state: %+v", cur)
	}
	if !cur.IsRecentFresh(time.Now()) {
		t.Fatal("recent activity should be fresh")
	}

	if _, err := st.InsertAct(Act{
		Activity: "bilibili", Target: "BV1Qpa86DErX", Title: "测试视频",
		Result: `{"summary":"ok"}`, Note: "感受", OK: true, Tokens: 123, DurationMS: 456,
	}); err != nil {
		t.Fatal(err)
	}
	acts, err := st.Acts(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || !acts[0].OK || acts[0].Tokens != 123 || acts[0].Title != "测试视频" {
		t.Fatalf("unexpected acts: %+v", acts)
	}
}

func TestFinishTaskActivityOnlyClearsOwnActivity(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.BeginActivity("file", "写个脚本", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTaskActivity("file", "写个脚本", "写好了", "挺顺手"); err != nil {
		t.Fatal(err)
	}
	cur := st.Current()
	if cur.IsActive() || cur.RecentKind != "file" || cur.RecentTitle != "写个脚本" {
		t.Fatalf("任务结束后应清空活动并写刚刚: %+v", cur)
	}

	// 任务期间她自己又开始了另一件事：收尾时不能把那个活动清掉。
	if err := st.BeginActivity("music", "碎碎念", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishTaskActivity("file", "写个脚本", "写好了", "挺顺手"); err != nil {
		t.Fatal(err)
	}
	cur = st.Current()
	if !cur.IsActive() || cur.ActivityKind != "music" || cur.ActivityTitle != "碎碎念" {
		t.Fatalf("不该清掉后来开始的活动: %+v", cur)
	}
	if cur.RecentKind != "file" {
		t.Fatalf("仍然要记录刚刚做过的任务: %+v", cur)
	}
}

func TestStatusContextMentionsVideo(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.FinishActivity("bilibili", "中文已死：为什么我们越来越不敢好好说话？", "总结", "有点戳中"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	got := w.StatusContext()
	if !strings.Contains(got, "看完了视频") {
		t.Fatalf("StatusContext = %q, want mention of 看完了视频", got)
	}
	if strings.Contains(got, "文章") {
		t.Fatalf("StatusContext = %q, must not call it an article", got)
	}
}

func TestActsPageCursor(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 5; i++ {
		if _, err := st.InsertAct(Act{
			Activity: "bilibili", Title: fmt.Sprintf("a%d", i), OK: true, TS: int64(100 + i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	page1, more, err := st.ActsPage(2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 || !more || page1[0].Title != "a4" || page1[1].Title != "a3" {
		t.Fatalf("第一页不对: %+v more=%v", page1, more)
	}
	page2, more, err := st.ActsPage(2, page1[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || !more || page2[0].Title != "a2" || page2[1].Title != "a1" {
		t.Fatalf("第二页不对: %+v more=%v", page2, more)
	}
	page3, more, err := st.ActsPage(2, page2[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(page3) != 1 || more || page3[0].Title != "a0" {
		t.Fatalf("第三页不对: %+v more=%v", page3, more)
	}
}

func TestExpireStimuli(t *testing.T) {
	st := newTestStore(t, true)
	old := time.Now().Add(-8 * 24 * time.Hour).Unix()
	if _, err := st.AddStimulus(Stimulus{Kind: "bilibili_link", RefID: "BVold", GroupID: "g1", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddStimulus(Stimulus{Kind: "bilibili_link", RefID: "BVnew", GroupID: "g1"}); err != nil {
		t.Fatal(err)
	}

	n, err := st.ExpireStimuli(7)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("应过期 1 条，got %d", n)
	}
	pending, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].RefID != "BVnew" {
		t.Fatalf("过期后只剩新条目: %+v", pending)
	}
}

func TestStimuliOrderedByInterest(t *testing.T) {
	st := newTestStore(t, true)
	_, _ = st.AddStimulus(Stimulus{Kind: "web_link", RefID: "low", GroupID: "g1", Interest: 0.3})
	_, _ = st.AddStimulus(Stimulus{Kind: "web_link", RefID: "high", GroupID: "g1", Interest: 0.9})
	list, err := st.Stimuli("pending", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].RefID != "high" {
		t.Fatalf("待看应按兴趣降序: %+v", list)
	}
}

func TestWatchedRecentlyIgnoresFailedActs(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now().Unix()

	if _, err := st.InsertAct(Act{Activity: "bilibili", Target: "BV1ok", OK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAct(Act{Activity: "bilibili", Target: "BV1fail", OK: false, Error: "网络错误"}); err != nil {
		t.Fatal(err)
	}

	if seen, err := st.WatchedRecently("BV1ok", now-3600); err != nil || !seen {
		t.Fatalf("成功看过的视频应判定为近期看过: seen=%v err=%v", seen, err)
	}
	if seen, err := st.WatchedRecently("BV1fail", now-3600); err != nil || seen {
		t.Fatalf("失败记录不应挡住重试: seen=%v err=%v", seen, err)
	}
	if seen, _ := st.WatchedRecently("BV1ok", now+3600); seen {
		t.Fatal("窗口之外的历史不应算近期")
	}
}

func TestStimuliQueue(t *testing.T) {
	st := newTestStore(t, true)
	base := Stimulus{
		Kind: "bilibili_link", RefID: "BV1Qpa86DErX", URL: "https://www.bilibili.com/video/BV1Qpa86DErX",
		Context: "小 A：好奇害死猫", GroupID: "g1", PersonID: "u1", SenderName: "小 A", Interest: 0.5,
	}
	added, err := st.AddStimulus(base)
	if err != nil || !added {
		t.Fatalf("first add = %v, %v", added, err)
	}
	added, err = st.AddStimulus(base)
	if err != nil {
		t.Fatal(err)
	}
	if added {
		t.Fatal("duplicate within 7 days should be ignored")
	}

	for i := 0; i < 10; i++ {
		_, _ = st.AddStimulus(Stimulus{
			Kind: "bilibili_link", RefID: "BV1Qpa86DE" + string(rune('A'+i)),
			GroupID: "g1", SenderName: "小 A",
		})
	}
	list, err := st.Stimuli("pending", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) > maxPendingStimuliPerGrp {
		t.Fatalf("per-group pending = %d, want <= %d", len(list), maxPendingStimuliPerGrp)
	}

	if err := st.SetStimulusStatus(list[0].ID, "ignored"); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.Stimuli("pending", 20)
	for _, it := range pending {
		if it.ID == list[0].ID {
			t.Fatal("ignored stimulus still in pending list")
		}
	}
}

func TestLastTaskByWish(t *testing.T) {
	st := newTestStore(t, true)
	first, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "写第一篇", Status: TaskDone, WishID: 1, Attempts: 1,
		Verdict: ResultCard{TaskID: 1, Verdict: "done", Summary: "写完第一节"}.Encode(),
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "写第二篇", Status: TaskFailed, WishID: 1, Attempts: 1,
		Verdict: ResultCard{TaskID: 2, Verdict: "failed", Missing: []string{"第二节"}, NextHint: "先补第二节"}.Encode(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 别的愿望、以及还在跑的任务都不该被当成"上一次做完的"。
	_, _ = st.CreateTask(&WorkTask{Origin: TaskOriginPsyche, Goal: "别的事", Status: TaskDone, WishID: 2})
	_, _ = st.CreateTask(&WorkTask{Origin: TaskOriginPsyche, Goal: "正在跑", Status: TaskRunning, WishID: 1})

	prev, err := st.LastTaskByWish(1)
	if err != nil || prev == nil {
		t.Fatalf("应取到愿望 1 的上一次任务: %v", err)
	}
	if prev.ID != second || prev.ID == first {
		t.Fatalf("应取最近一件已结束的任务，got %d（first=%d）", prev.ID, first)
	}
	if card := ParseResultCard(prev.Verdict); card.NextHint != "先补第二节" {
		t.Fatalf("结果卡应能读回来: %+v", card)
	}
	if got, _ := st.LastTaskByWish(0); got != nil {
		t.Fatal("愿望 0 不该有任务")
	}
}

func TestStoreDisabledAndFail(t *testing.T) {
	st := newTestStore(t, false)
	if st.Current().Enabled {
		t.Fatal("default enabled should be false")
	}
	if err := st.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !st.Current().Enabled {
		t.Fatal("SetEnabled(true) did not persist")
	}

	if err := st.FailActivity("接口失败"); err != nil {
		t.Fatal(err)
	}
	if st.Current().LastError != "接口失败" || st.Current().IsActive() {
		t.Fatalf("unexpected failed state: %+v", st.Current())
	}
}
