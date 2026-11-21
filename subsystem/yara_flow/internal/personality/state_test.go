package personality

import (
	"math"
	"testing"
	"time"
)

func TestNewEmotionalState(t *testing.T) {
	s := NewEmotionalState()
	if s == nil {
		t.Fatal("NewEmotionalState should not return nil")
	}
	cases := []struct {
		name string
		got  float64
		want float64
	}{
		{"Happiness", s.Happiness, 0.7},
		{"Energy", s.Energy, 0.7},
		{"Calmness", s.Calmness, 0.7},
		{"Excitement", s.Excitement, 0.5},
		{"Curiosity", s.Curiosity, 0.5},
		{"Boredom", s.Boredom, 0.2},
	}
	for _, c := range cases {
		if math.Abs(c.got-c.want) > 1e-9 {
			t.Errorf("%s = %f, want %f", c.name, c.got, c.want)
		}
	}
}

func TestEmotionalStateUpdatePraised(t *testing.T) {
	s := NewEmotionalState()
	beforeH := s.Happiness
	beforeE := s.Excitement

	s.Update(TriggerPraised)

	if s.Happiness <= beforeH {
		t.Errorf("Happiness should increase after praise: %f <= %f", s.Happiness, beforeH)
	}
	if s.Excitement <= beforeE {
		t.Errorf("Excitement should increase after praise: %f <= %f", s.Excitement, beforeE)
	}
	if s.Happiness-beforeH > 0.034 {
		t.Errorf("single praise moved mood too far: %f", s.Happiness-beforeH)
	}
}

func TestEmotionalStateUpdateCriticized(t *testing.T) {
	s := NewEmotionalState()
	beforeH := s.Happiness

	s.Update(TriggerCriticized)

	if s.Happiness >= beforeH {
		t.Errorf("Happiness should decrease after criticism: %f >= %f", s.Happiness, beforeH)
	}
}

func TestEmotionalStateUpdateThanked(t *testing.T) {
	s := NewEmotionalState()
	beforeH := s.Happiness

	s.Update(TriggerThanked)

	if s.Happiness <= beforeH {
		t.Errorf("Happiness should increase after thanks: %f <= %f", s.Happiness, beforeH)
	}
}

func TestEmotionalStateUpdateHappyShare(t *testing.T) {
	s := NewEmotionalState()
	beforeH := s.Happiness
	beforeE := s.Excitement

	s.Update(TriggerHappyShare)

	if s.Happiness <= beforeH {
		t.Errorf("Happiness should increase on good news share: %f <= %f", s.Happiness, beforeH)
	}
	if s.Excitement <= beforeE {
		t.Errorf("Excitement should increase on good news share: %f <= %f", s.Excitement, beforeE)
	}
}

func TestEmotionalStateUpdateFunnyMessage(t *testing.T) {
	s := NewEmotionalState()
	beforeH := s.Happiness
	beforeE := s.Excitement

	s.Update(TriggerFunnyMessage)

	if s.Happiness <= beforeH {
		t.Errorf("Happiness should increase for funny message: %f <= %f", s.Happiness, beforeH)
	}
	if s.Excitement <= beforeE {
		t.Errorf("Excitement should increase for funny message: %f <= %f", s.Excitement, beforeE)
	}
}

func TestEmotionalStateMoodLabel(t *testing.T) {
	s := NewEmotionalState()
	if label := s.MoodLabel(); label != "平静自然" {
		t.Errorf("default MoodLabel = %s, want 平静自然", label)
	}
}

func TestEmotionalStateMoodLabelExcited(t *testing.T) {
	s := NewEmotionalState()
	s.Happiness = 0.9
	s.Energy = 0.8
	if label := s.MoodLabel(); label != "开心兴奋" {
		t.Errorf("MoodLabel = %s, want 开心兴奋", label)
	}
}

func TestEmotionalStateMoodLabelLow(t *testing.T) {
	s := NewEmotionalState()
	s.Happiness = 0.1
	if label := s.MoodLabel(); label != "有点低落" {
		t.Errorf("MoodLabel = %s, want 有点低落", label)
	}
}

func TestEmotionalStateMoodLabelTired(t *testing.T) {
	s := NewEmotionalState()
	s.Energy = 0.2
	if label := s.MoodLabel(); label != "有些疲惫" {
		t.Errorf("MoodLabel = %s, want 有些疲惫", label)
	}
}

func TestEmotionalStateClamped(t *testing.T) {
	s := NewEmotionalState()
	for i := 0; i < 100; i++ {
		s.Update(TriggerPraised)
	}
	if s.Happiness > 1.0 || s.Happiness < 0 {
		t.Errorf("Happiness should be clamped [0,1]: %f", s.Happiness)
	}
	for i := 0; i < 100; i++ {
		s.Update(TriggerCriticized)
	}
	if s.Happiness > 1.0 || s.Happiness < 0 {
		t.Errorf("Happiness should be clamped [0,1] after criticism: %f", s.Happiness)
	}
}

// TestEmotionFallsBack 验证：连续被夸不会长期钉在满格，时间推进后会回到基线附近。
func TestEmotionFallsBack(t *testing.T) {
	s := NewEmotionalState()
	for i := 0; i < 20; i++ {
		s.Update(TriggerPraised)
	}
	if s.Happiness < 0.8 {
		t.Errorf("repeated praise should push happiness up, got %f", s.Happiness)
	}

	s.mu.Lock()
	s.lastUpdate = time.Now().Add(-6 * time.Hour)
	s.mu.Unlock()
	s.Decay()

	if s.Happiness > 0.8 {
		t.Errorf("after 6h happiness should come down, still %f", s.Happiness)
	}
	if s.Happiness < 0.6 {
		t.Errorf("fallback should keep a baseline, happiness fell to %f", s.Happiness)
	}
}

// TestBoredomRecovers 验证无聊被压到低位后能回升。
func TestBoredomRecovers(t *testing.T) {
	s := NewEmotionalState()
	for i := 0; i < 20; i++ {
		s.Update(TriggerPraised)
	}
	if s.Boredom > 0.1 {
		t.Fatalf("repeated praise should lower boredom, got %f", s.Boredom)
	}

	s.mu.Lock()
	s.lastUpdate = time.Now().Add(-3 * time.Hour)
	s.mu.Unlock()
	s.Decay()

	if s.Boredom < 0.15 {
		t.Errorf("boredom should recover after 3h, still %f", s.Boredom)
	}
}

func TestDecayNote(t *testing.T) {
	s := NewEmotionalState()
	for i := 0; i < 30; i++ {
		s.Update(TriggerPraised)
	}

	s.mu.Lock()
	s.lastUpdate = time.Now().Add(-6 * time.Hour)
	s.mu.Unlock()
	note := s.Decay()
	if note == nil {
		t.Fatal("expected a decay note")
	}
	if note.Delta >= 0 {
		t.Errorf("expected mood to fall, delta=%f", note.Delta)
	}
	if note.Reason == "" {
		t.Error("decay note reason should not be empty")
	}
	if math.Abs(note.Mood-s.Happiness) > 1e-9 {
		t.Errorf("note mood %f != state happiness %f", note.Mood, s.Happiness)
	}
}

func TestApplyJudgmentSaturation(t *testing.T) {
	s := NewEmotionalState()
	s.Apply(0.88, 0.7, 0.7, 0.5, 0.5, 0.2, time.Now(), "", 0, 0.88, 0, 0)
	out := s.ApplyJudgment(EmotionJudgment{MoodDelta: 9})
	if !out.Applied {
		t.Fatal("judgment should apply")
	}
	if out.MoodDelta > 0.016 || out.MoodDelta < 0.014 {
		t.Errorf("saturated mood delta = %f, want ~0.015", out.MoodDelta)
	}

	s.Apply(0.35, 0.7, 0.7, 0.5, 0.5, 0.2, time.Now(), "", 0, 0.35, 0, 0)
	out = s.ApplyJudgment(EmotionJudgment{MoodDelta: -9})
	if out.MoodDelta > -0.014 || out.MoodDelta < -0.016 {
		t.Errorf("bottom saturated mood delta = %f, want ~-0.015", out.MoodDelta)
	}
}

func TestApplyJudgmentMinorAndAccumulation(t *testing.T) {
	s := NewEmotionalState()
	out := s.ApplyJudgment(EmotionJudgment{MoodDelta: 2})
	if !out.Minor {
		t.Fatal("delta 2 should be minor")
	}
	if _, since, _ := s.Meta(); since != 2 {
		t.Errorf("sinceInject = %f, want 2", since)
	}

	out = s.ApplyJudgment(EmotionJudgment{MoodDelta: 2})
	if out.Minor {
		t.Fatal("second minor change should be promoted after accumulation")
	}

	s.MarkInjected(42)
	if s.LastInjectedID() != 42 {
		t.Errorf("LastInjectedID = %d, want 42", s.LastInjectedID())
	}
	if _, since, _ := s.Meta(); since != 0 {
		t.Errorf("sinceInject should reset after injection, got %f", since)
	}
}

func TestApplyJudgmentSignificant(t *testing.T) {
	s := NewEmotionalState()
	out := s.ApplyJudgment(EmotionJudgment{Boredom: 5})
	if out.Minor {
		t.Fatal("dim delta 5 should be significant")
	}
	if s.Boredom <= 0.2 {
		t.Errorf("boredom should increase, got %f", s.Boredom)
	}
}

func TestClamp(t *testing.T) {
	tests := []struct {
		v, lo, hi, expected float64
	}{
		{0.5, 0, 1, 0.5},
		{1.5, 0, 1, 1.0},
		{-0.5, 0, 1, 0.0},
		{0.0, 0, 1, 0.0},
		{1.0, 0, 1, 1.0},
	}
	for _, tc := range tests {
		if result := clamp(tc.v, tc.lo, tc.hi); result != tc.expected {
			t.Errorf("clamp(%f, %f, %f) = %f, want %f", tc.v, tc.lo, tc.hi, result, tc.expected)
		}
	}
}
