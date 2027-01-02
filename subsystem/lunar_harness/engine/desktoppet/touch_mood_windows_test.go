//go:build windows

package desktoppet

// touch_mood_windows_test.go 桌宠触摸心情联动回归测试。

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestApplyTouchMoodAddsValueAndRespectsCap(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)

	// 先压到距上限 2 点，验证动作额度会被上限截断且反馈显示实际增量。
	snap := petstate.Snapshot(now)
	petstate.AdjustMood(petstate.PersonaLunar, petstate.MoodMax-2-snap.MoodOf(petstate.PersonaLunar), "")
	outcome := clickOutcome{
		Action:   petInteraction{label: "抱一下", moodGain: 5},
		MoodGain: 5,
	}
	if outcome.MoodGain < 1 || outcome.MoodGain > 5 {
		t.Fatalf("触摸心情额度应在 1-5 区间，实际 %d", outcome.MoodGain)
	}
	applied, label := applyTouchMood(outcome)
	if applied != 2 {
		t.Fatalf("接近上限时应只增加 2 点，实际 %+d", applied)
	}
	if label != "抱一下 · 心情+2" {
		t.Fatalf("应显示实际心情变化，实际 %q", label)
	}
	if got := petstate.Snapshot(now).MoodOf(petstate.PersonaLunar); got != petstate.MoodMax {
		t.Fatalf("心情应到达上限 %d，实际 %d", petstate.MoodMax, got)
	}

	// 已达上限再次触摸：不再增加，反馈提示心情已满。
	applied, label = applyTouchMood(outcome)
	if applied != 0 {
		t.Fatalf("心情已满时不应继续增加，实际 %+d", applied)
	}
	if !strings.Contains(label, "心情已满") {
		t.Fatalf("心情已满时应给出反馈，实际 %q", label)
	}

	// 普通状态下按动作对应额度增加 1-5 点。
	petstate.AdjustMood(petstate.PersonaLunar, 40-petstate.Snapshot(now).MoodOf(petstate.PersonaLunar), "")
	for _, action := range petInteractions {
		before := petstate.Snapshot(now).MoodOf(petstate.PersonaLunar)
		if before+action.moodGain > petstate.MoodMax {
			petstate.AdjustMood(petstate.PersonaLunar, 30-before, "")
			before = 30
		}
		got, gotLabel := applyTouchMood(clickOutcome{Action: action, MoodGain: action.moodGain})
		if got != action.moodGain {
			t.Errorf("%s 应增加 %d 点心情，实际 %+d", action.label, action.moodGain, got)
		}
		if !strings.Contains(gotLabel, action.label) || !strings.Contains(gotLabel, "+") {
			t.Errorf("%s 的反馈标签异常: %q", action.label, gotLabel)
		}
		if after := petstate.Snapshot(now).MoodOf(petstate.PersonaLunar); after != before+action.moodGain {
			t.Errorf("%s 后心情应为 %d，实际 %d", action.label, before+action.moodGain, after)
		}
	}
}
