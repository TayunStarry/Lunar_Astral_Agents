package psyche

import (
	"testing"
	"time"
)

func TestTokensSinceOnlyCountsToday(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.RecordUsage("think", 100); err != nil {
		t.Fatal(err)
	}
	// 昨天的一条记账不应该算进今天。
	yesterday := startOfDay(time.Now()) - 3600
	if _, err := st.db.Exec(`
		INSERT INTO psyche_acts (ts, activity, target, title, result, note, ok, tokens, duration_ms, error)
		VALUES (?, 'llm', 'think', '', '', '', 1, 500, 0, '')`, yesterday); err != nil {
		t.Fatal(err)
	}

	used, err := st.TokensSince(startOfDay(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if used != 100 {
		t.Fatalf("今日用量 = %d, want 100", used)
	}
	all, err := st.TokensSince(yesterday)
	if err != nil {
		t.Fatal(err)
	}
	if all != 600 {
		t.Fatalf("含昨天的用量 = %d, want 600", all)
	}
}

func TestRecordUsageHiddenFromActLog(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.RecordUsage("diary", 80); err != nil {
		t.Fatal(err)
	}
	acts, err := st.Acts(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 0 {
		t.Fatalf("token 记账不应出现在活动日志里: %+v", acts)
	}
	page, _, err := st.ActsPage(10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 0 {
		t.Fatalf("token 记账不应出现在分页活动日志里: %+v", page)
	}
}

func TestBudgetDormantOnLimit(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, dailyTokenBudget: 100}
	if w.budgetDormant() {
		t.Fatal("还没花钱就不该休眠")
	}
	w.recordUsage("think", 100)
	if !w.budgetDormant() {
		t.Fatal("达到每日上限后应进入休眠")
	}
	budget := w.BudgetJSON()
	if budget["dormant"] != true || budget["limit"] != 100 || budget["used"] != 100 {
		t.Fatalf("预算状态不对: %+v", budget)
	}
}

func TestBudgetDefaultsWhenUnset(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	if got := w.dailyBudgetLimit(); got != defaultDailyTokenBudget {
		t.Fatalf("默认预算 = %d, want %d", got, defaultDailyTokenBudget)
	}
	if got := w.consecutiveFailureLimit(); got != defaultConsecutiveFailures {
		t.Fatalf("默认失败阈值 = %d, want %d", got, defaultConsecutiveFailures)
	}
}

func TestFailureBackoffGrowth(t *testing.T) {
	cases := []struct {
		streak int
		want   time.Duration
	}{
		{2, 0},
		{3, time.Hour},
		{4, 2 * time.Hour},
		{5, 4 * time.Hour},
		{9, 4 * time.Hour},
	}
	for _, c := range cases {
		if got := failureBackoff(c.streak, 3); got != c.want {
			t.Fatalf("streak=%d backoff=%v, want %v", c.streak, got, c.want)
		}
	}
}

func TestFailureStreakAndBlocking(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	// 一次成功 + 两次失败：连续失败只算 2，还没到阈值。
	_, _ = st.InsertAct(Act{Activity: "bilibili", OK: true, TS: now.Add(-30 * time.Minute).Unix()})
	_, _ = st.InsertAct(Act{Activity: "bilibili", OK: false, TS: now.Add(-20 * time.Minute).Unix()})
	_, _ = st.InsertAct(Act{Activity: "bilibili", OK: false, TS: now.Add(-10 * time.Minute).Unix()})

	w := &Watcher{store: st, consecutiveFailures: 3}
	streak, lastAt, err := st.FailureStreak("bilibili", 10)
	if err != nil {
		t.Fatal(err)
	}
	if streak != 2 || lastAt != now.Add(-10*time.Minute).Unix() {
		t.Fatalf("连续失败 = %d, last=%d", streak, lastAt)
	}
	if _, blocked := w.blockedByFailures("bilibili", now); blocked {
		t.Fatal("没到阈值不该退避")
	}

	// 再失败一次：达到 3 次，进入 1 小时冷却。
	_, _ = st.InsertAct(Act{Activity: "bilibili", OK: false, TS: now.Unix()})
	if _, blocked := w.blockedByFailures("bilibili", now); !blocked {
		t.Fatal("连续失败 3 次后应退避")
	}
	if _, blocked := w.blockedByFailures("bilibili", now.Add(2*time.Hour)); blocked {
		t.Fatal("冷却 1 小时后应恢复")
	}

	// 成功一次后连续失败清零。
	_, _ = st.InsertAct(Act{Activity: "bilibili", OK: true, TS: now.Add(time.Minute).Unix()})
	if streak, _, _ := st.FailureStreak("bilibili", 10); streak != 0 {
		t.Fatalf("成功后连续失败应清零, got %d", streak)
	}
}

func TestTaskTokenSegmentsSum(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	task := &WorkTask{}
	segments := []int{120, 80, 40}
	for _, n := range segments {
		if got := w.recordTaskTokens(&LifeTask{Tokens: n}); got != n {
			t.Fatalf("本段记账 = %d, want %d", got, n)
		}
		task.TokensUsed += n
	}
	used, err := st.TokensSince(startOfDay(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if task.TokensUsed != 240 || used != 240 {
		t.Fatalf("多段累计 = task:%d budget:%d, want 240", task.TokensUsed, used)
	}
}

func TestFailureKindsCoverAllActivities(t *testing.T) {
	want := map[string]bool{
		"file": false, "bilibili": false, "web_search": false, "web": false,
		"forum": false, "music": false, "bilibili_social": false,
	}
	for _, kind := range failureKinds() {
		if _, ok := want[kind]; !ok {
			t.Fatalf("冷却清单出现未知 activity %q", kind)
		}
		want[kind] = true
	}
	for kind, seen := range want {
		if !seen {
			t.Fatalf("冷却清单漏掉 %q", kind)
		}
	}
	if len(failureKinds()) != len(want) {
		t.Fatalf("冷却清单应去重: %v", failureKinds())
	}
}

func TestActionActivityMapping(t *testing.T) {
	cases := map[string]string{
		"bilibili":   "bilibili",
		"music":      "music",
		"web_search": "web_search",
		"web_read":   "web",
		"task":       "file",
		"rest":       "",
		"none":       "",
	}
	for action, want := range cases {
		if got := actionActivity(action); got != want {
			t.Fatalf("actionActivity(%q) = %q, want %q", action, got, want)
		}
	}
}
