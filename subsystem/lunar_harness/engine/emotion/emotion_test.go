package emotion

// emotion_test.go 情绪引擎基础用例：词表校验、每日心情浮动与心情推动。

import (
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func setupTestState() {
	Reset()
	mu.Lock()
	ensureLoadedLocked()
	state.BaseVectors = make(map[string][]float32, len(labels))
	for i, label := range labels {
		state.BaseVectors[label] = []float32{float32(i + 1), 1}
	}
	state.Moods = map[string]*MoodState{}
	for _, persona := range moodOwners {
		weights := make(map[string]float64, len(labels))
		for _, label := range labels {
			weights[label] = 1.0 / float64(len(labels))
		}
		state.Moods[persona] = &MoodState{
			Vector:  []float32{1, 1},
			Weights: weights,
		}
	}
	state.Model = "test"
	state.Dim = 2
	initialized = true
	loaded = true
	mu.Unlock()
}

func TestIsMoodLabel(t *testing.T) {
	for _, label := range []string{"开心", "失望", "遗憾", "焦急", "期待"} {
		if !IsMoodLabel(label) {
			t.Fatalf("情绪词表缺少 %q", label)
		}
	}
	if IsMoodLabel("不存在的情绪") {
		t.Fatal("非法标签不应通过校验")
	}
}

func TestApplyDailyDriftOncePerDay(t *testing.T) {
	setupTestState()
	oldFloat, oldInt := moodDriftRandFloat, moodDriftRandInt
	moodDriftRandFloat = func() float64 { return 0.5 }
	moodDriftRandInt = func(n int) int {
		if n <= 0 {
			return 0
		}
		return n - 1
	}
	t.Cleanup(func() {
		moodDriftRandFloat = oldFloat
		moodDriftRandInt = oldInt
		Reset()
	})

	day1 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.Local)
	if !ApplyDailyDrift(day1) {
		t.Fatal("新的一天应施加心情浮动")
	}
	if ApplyDailyDrift(day1.Add(2 * time.Hour)) {
		t.Fatal("同一天不应重复施加心情浮动")
	}
	if !ApplyDailyDrift(day1.AddDate(0, 0, 1)) {
		t.Fatal("跨天后应再次施加心情浮动")
	}
	snapshot := SnapshotMood(agentinfo.PersonaLunar)
	if snapshot.Label == "" {
		t.Fatal("心情快照缺少标签")
	}
}

func TestNudgeMoodChangesDominantWeight(t *testing.T) {
	setupTestState()
	t.Cleanup(Reset)
	for i := 0; i < 3; i++ {
		if !NudgeMood(agentinfo.PersonaCrystal, "焦急", 0.3) {
			t.Fatal("心情推动应成功")
		}
	}
	if got := SnapshotMood(agentinfo.PersonaCrystal).Label; got != "焦急" {
		t.Fatalf("连续推动后主导情绪应为焦急，实际 %q", got)
	}
	if NudgeMood(agentinfo.PersonaLunar, "非法情绪", 0.2) {
		t.Fatal("非法标签不应推动成功")
	}
}

func TestNudgeMoodWithReasonAndSpeechHint(t *testing.T) {
	setupTestState()
	t.Cleanup(Reset)
	if !NudgeMoodWithReason(agentinfo.PersonaLunar, "失望", 0.35, "草稿被指出失衡") {
		t.Fatal("带原因的心情推动应成功")
	}
	snapshot := SnapshotMood(agentinfo.PersonaLunar)
	if snapshot.Reason != "草稿被指出失衡" {
		t.Fatalf("心情原因未记录: %q", snapshot.Reason)
	}
	if snapshot.Strength <= 0 {
		t.Fatalf("心情强度应大于 0: %v", snapshot.Strength)
	}
	if hint := MoodSpeechHint("失望"); hint == "" {
		t.Fatal("失望心情应提供表达倾向")
	}
}
