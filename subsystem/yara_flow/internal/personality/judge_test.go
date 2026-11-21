package personality

import (
	"strings"
	"testing"
)

func TestParseEmotionJudgmentFenced(t *testing.T) {
	raw := "```json\n{\"mood_delta\": 4, \"dims\": {\"excitement\": 6, \"boredom\": -3}, \"reason\": \"对方说了件好事，我跟着高兴了一阵\", \"confidence\": 0.86}\n```"
	j, err := ParseEmotionJudgment(raw)
	if err != nil {
		t.Fatalf("ParseEmotionJudgment error: %v", err)
	}
	if j.MoodDelta != 4 || j.Excitement != 6 || j.Boredom != -3 {
		t.Errorf("unexpected judgment: %+v", j)
	}
	if !strings.Contains(j.Reason, "高兴") {
		t.Errorf("unexpected reason: %q", j.Reason)
	}
	if j.Confidence != 0.86 {
		t.Errorf("confidence = %f, want 0.86", j.Confidence)
	}
}

func TestParseEmotionJudgmentClamps(t *testing.T) {
	j, err := ParseEmotionJudgment(`前缀 {"mood_delta": 99, "dims": {"energy": -99}, "confidence": 9} 后缀`)
	if err != nil {
		t.Fatalf("ParseEmotionJudgment error: %v", err)
	}
	if j.MoodDelta != 10 {
		t.Errorf("MoodDelta = %f, want 10", j.MoodDelta)
	}
	if j.Energy != -10 {
		t.Errorf("Energy = %f, want -10", j.Energy)
	}
	if j.Confidence != 1 {
		t.Errorf("Confidence = %f, want 1", j.Confidence)
	}
}

func TestParseEmotionJudgmentEmpty(t *testing.T) {
	if _, err := ParseEmotionJudgment("  "); err == nil {
		t.Fatal("empty output should return an error")
	}
	if _, err := ParseEmotionJudgment("not json"); err == nil {
		t.Fatal("non-JSON output should return an error")
	}
}

func TestParseEmotionJudgmentNoop(t *testing.T) {
	j, err := ParseEmotionJudgment(`{"mood_delta":0,"dims":{},"reason":"","confidence":0.5}`)
	if err != nil {
		t.Fatalf("ParseEmotionJudgment error: %v", err)
	}
	if !j.IsNoop() {
		t.Errorf("expected noop, got %+v", j)
	}
}

func TestCleanReason(t *testing.T) {
	long := "对方想叫叫你，看看你开不开心，我回复很开心，对方夸我棒宝宝，"
	got := cleanReason(long)
	if strings.HasSuffix(got, "，") || strings.HasSuffix(got, ",") {
		t.Errorf("reason should not end with a comma: %q", got)
	}
	if n := len([]rune(got)); n > 30 {
		t.Errorf("reason too long: %d chars %q", n, got)
	}
	if got := cleanReason("“今天被夸了，心里软了一下”"); got != "今天被夸了，心里软了一下" {
		t.Errorf("quotes should be trimmed, got %q", got)
	}
}

func TestJudgePromptContainsSceneAndTranscript(t *testing.T) {
	sys := buildJudgeSystem(JudgeInput{
		Scene: "群聊「家人群」；成员：小明#1234",
	})
	if !strings.Contains(sys, "家人群") {
		t.Error("scene should be in judge system prompt")
	}

	user := buildJudgeUser(JudgeInput{
		Transcript: "[你] 在呢\n[对方·小明#1234] 今天好累",
		UserText:   "今天好累",
		ReplyText:  "那就早点休息呀",
	})
	if !strings.Contains(user, "[对方·小明#1234]") {
		t.Error("transcript should be passed through")
	}
	if !strings.Contains(user, "那就早点休息呀") {
		t.Error("reply text should be passed through")
	}
}
