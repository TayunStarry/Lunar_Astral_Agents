package personality

import "testing"

func TestReplyStyleDegreesFull(t *testing.T) {
	s := NewEmotionalState()
	s.Happiness = 0.9
	s.Energy = 0.85
	s.Excitement = 0.6
	s.Calmness = 0.85
	s.Curiosity = 0.8
	s.Boredom = 0.1

	rs := s.replyStyleDegrees()
	if rs.Mood != "心情不错" {
		t.Errorf("Mood = %q, want 心情不错", rs.Mood)
	}
	if rs.Vitality != "精力充沛" {
		t.Errorf("Vitality = %q, want 精力充沛", rs.Vitality)
	}
	if rs.State != "轻松安定" {
		t.Errorf("State = %q, want 轻松安定", rs.State)
	}
	if rs.Interest != "兴致正高，想多问问多了解" {
		t.Errorf("Interest = %q, want 兴致正高", rs.Interest)
	}
}

func TestReplyStyleDegreesLow(t *testing.T) {
	s := NewEmotionalState()
	s.Happiness = 0.2
	s.Energy = 0.2
	s.Excitement = 0.6
	s.Calmness = 0.2
	s.Curiosity = 0.2
	s.Boredom = 0.9

	rs := s.replyStyleDegrees()
	if rs.Mood != "有些低落" {
		t.Errorf("Mood = %q, want 有些低落", rs.Mood)
	}
	if rs.Vitality != "有点疲惫，想省着点力气" {
		t.Errorf("Vitality = %q, want 疲惫", rs.Vitality)
	}
	if rs.State != "不太淡定，有点急躁" {
		t.Errorf("State = %q, want 急躁", rs.State)
	}
	if rs.Interest != "有点无聊，想找点有趣的事聊" {
		t.Errorf("Interest = %q, want 无聊", rs.Interest)
	}
}

func TestReplyStyleDegreesExcitement(t *testing.T) {
	s := NewEmotionalState()
	s.Happiness = 0.6
	s.Energy = 0.5
	s.Excitement = 0.9
	s.Calmness = 0.7
	s.Curiosity = 0.4
	s.Boredom = 0.2

	rs := s.replyStyleDegrees()
	if rs.State != "有点兴奋上头" {
		t.Errorf("State = %q, want 有点兴奋上头", rs.State)
	}
}

func TestReplyBonusClampLow(t *testing.T) {
	s := NewEmotionalState()
	// 疲惫+焦躁（低能量低平静），但心情不低落、也不无聊 → 净想少理，应钳到下限
	s.Happiness = 0.6
	s.Energy = 0.1
	s.Calmness = 0.1
	s.Boredom = 0.3
	if b := s.ReplyBonus(); b != -0.15 {
		t.Errorf("clamp low bonus = %f, want -0.15", b)
	}
}

func TestReplyBonusUp(t *testing.T) {
	s := NewEmotionalState()
	// 低落但还有精力、够平静 → 想被陪，正向
	s.Happiness = 0.2
	s.Energy = 0.6
	s.Calmness = 0.6
	s.Boredom = 0.2
	if b := s.ReplyBonus(); b <= 0 || b > 0.15 {
		t.Errorf("up bonus = %f, want in (0, 0.15]", b)
	}
}
