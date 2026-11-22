package life

// decision_test.go 新判定机制：50% 发呆、唯一事件直执行、多选走生活选择、额度耗尽发呆。

import (
	"context"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/chain/viewer"
)

func setDecisionState(t *testing.T, used map[string]int, diaryAt time.Time) {
	t.Helper()
	mu.Lock()
	state.Used = used
	state.DiaryAt = diaryAt.Unix()
	saveStateLocked()
	mu.Unlock()
}

func usedSnapshot() map[string]int {
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]int, len(state.Used))
	for kind, count := range state.Used {
		out[kind] = count
	}
	return out
}

func TestDecisionDazeDoesNotConsumeQuota(t *testing.T) {
	resetLifeForTest(t)
	randHook = func(int) int { return 0 }
	chooseLifeEventHook = func(context.Context, ChoiceRequest) (string, error) {
		t.Fatal("发呆轮不应调用生活选择智能体")
		return "", nil
	}
	before := usedSnapshot()

	if err := stepWholeRound(t); err != nil {
		t.Fatal(err)
	}
	summary, ok := LastRoundSummary()
	if !ok || summary.Branch != "daze" {
		t.Fatalf("应记录 daze 分支，实际 %+v（%v）", summary, ok)
	}
	after := usedSnapshot()
	if len(after) != len(before) {
		t.Fatalf("发呆不应新增额度消耗，实际 %v → %v", before, after)
	}
	for kind, count := range before {
		if after[kind] != count {
			t.Fatalf("发呆不应消耗额度：%s %d → %d", kind, count, after[kind])
		}
	}
}

func TestDecisionSingleAvailableRunsWithoutModel(t *testing.T) {
	resetLifeForTest(t)
	randHook = func(int) int { return dazeChance }
	setDecisionState(t, map[string]int{
		"watch": 11, "forum": 6, "creative": 32, "speak": 6, "diary": 1,
	}, time.Now())
	chooseLifeEventHook = func(context.Context, ChoiceRequest) (string, error) {
		t.Fatal("只有一种可选事件时不应调用生活选择智能体")
		return "", nil
	}
	watchStepHook = func(context.Context, string) (viewer.WatchOutcome, error) {
		return viewer.WatchOutcome{Triggered: true, Title: "测试视频", SegmentIndex: 1, SegmentTotal: 2}, nil
	}

	if err := stepWholeRound(t); err != nil {
		t.Fatal(err)
	}
	if got := usedSnapshot()["watch"]; got != 12 {
		t.Fatalf("唯一事件应直接执行并扣减额度，watch=%d", got)
	}
	summary, _ := LastRoundSummary()
	if summary.Branch != "watch" {
		t.Fatalf("应直接执行 watch，实际分支 %q", summary.Branch)
	}
}

func TestDecisionModelSeesOnlyAvailableCandidates(t *testing.T) {
	resetLifeForTest(t)
	randHook = func(int) int { return dazeChance }
	setDecisionState(t, map[string]int{
		"forum": 6, "creative": 32, "diary": 1,
	}, time.Now())

	var gotCandidates []EventCandidate
	chooseLifeEventHook = func(_ context.Context, req ChoiceRequest) (string, error) {
		gotCandidates = append([]EventCandidate(nil), req.Candidates...)
		return "watch", nil
	}
	watchStepHook = func(context.Context, string) (viewer.WatchOutcome, error) {
		return viewer.WatchOutcome{Triggered: true, Title: "测试视频", SegmentIndex: 1, SegmentTotal: 2}, nil
	}

	if err := stepWholeRound(t); err != nil {
		t.Fatal(err)
	}
	if len(gotCandidates) != 2 {
		t.Fatalf("应只剩 watch 与 speak 可选，实际 %+v", gotCandidates)
	}
	seen := map[string]bool{}
	for _, candidate := range gotCandidates {
		seen[candidate.ID] = true
		if candidate.Remaining <= 0 {
			t.Fatalf("候选应仍有额度，实际 %+v", candidate)
		}
	}
	if !seen["watch"] || !seen["speak"] {
		t.Fatalf("候选应包含 watch 与 speak，实际 %+v", gotCandidates)
	}
}

func TestDecisionAllQuotasExhaustedDazes(t *testing.T) {
	resetLifeForTest(t)
	randHook = func(int) int { return dazeChance }
	setDecisionState(t, map[string]int{
		"watch": 12, "forum": 6, "creative": 32, "speak": 6, "diary": 1,
	}, time.Now())
	chooseLifeEventHook = func(context.Context, ChoiceRequest) (string, error) {
		t.Fatal("额度耗尽时不应调用生活选择智能体")
		return "", nil
	}
	before := usedSnapshot()

	if err := stepWholeRound(t); err != nil {
		t.Fatal(err)
	}
	summary, _ := LastRoundSummary()
	if summary.Branch != "daze" {
		t.Fatalf("额度耗尽应发呆，实际分支 %q", summary.Branch)
	}
	after := usedSnapshot()
	if len(after) != len(before) {
		t.Fatalf("发呆不应改变额度，实际 %v → %v", before, after)
	}
	for kind, count := range before {
		if after[kind] != count {
			t.Fatalf("发呆不应改变额度：%s %d → %d", kind, count, after[kind])
		}
	}
}
