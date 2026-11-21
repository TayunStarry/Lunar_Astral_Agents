package personality

// 这个文件负责把"语瞳自己的六维情绪"翻译成两样东西：
//  1. ReplyStyle：供回复决策看到的"人话档位"（让 planner 据此贴合语气）。
//  2. ReplyBonus：影响触发率（该不该回）的一个小偏移，纯规则、零 LLM、始终开启。
// 二者都从同一个 EmotionalState 取值，保证情绪只管理一处。

// ReplyStyle 把六维情绪折叠成四个说话维度，避免把裸数值丢给回复模型让它去猜 0.87 是什么。
type ReplyStyle struct {
	Mood     string // 心情（来自 happiness）
	Vitality string // 活力（来自 energy）
	State    string // 安定/兴奋（来自 calmness/excitement）
	Interest string // 兴致（来自 curiosity/boredom）
}

// replyStyleDegrees 一次性换算当前情绪 → 回复档位。调用方须已持锁。
func (s *EmotionalState) replyStyleDegrees() ReplyStyle {
	h, e, ex, c, b, cu := s.Happiness, s.Energy, s.Excitement, s.Calmness, s.Boredom, s.Curiosity
	rs := ReplyStyle{}

	switch {
	case h > 0.65:
		rs.Mood = "心情不错"
	case h >= 0.4:
		rs.Mood = "心情平稳"
	default:
		rs.Mood = "有些低落"
	}

	switch {
	case e > 0.7:
		rs.Vitality = "精力充沛"
	case e >= 0.4:
		rs.Vitality = "状态一般"
	default:
		rs.Vitality = "有点疲惫，想省着点力气"
	}

	switch {
	case c < 0.4:
		rs.State = "不太淡定，有点急躁"
	case ex > 0.7:
		rs.State = "有点兴奋上头"
	case c >= 0.7:
		rs.State = "轻松安定"
	default:
		rs.State = "情绪平稳"
	}

	switch {
	case b > 0.6:
		rs.Interest = "有点无聊，想找点有趣的事聊"
	case cu > 0.7:
		rs.Interest = "兴致正高，想多问问多了解"
	default:
		rs.Interest = "兴致一般，正常聊就好"
	}

	return rs
}

// ReplyStyle 返回当前情绪 → 回复档位（带锁），供回复决策注入上下文。
func (s *EmotionalState) ReplyStyle() ReplyStyle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replyStyleDegrees()
}

// ReplyBonus 根据语瞳当前情绪，给出触发率应叠加的偏移（-0.15..+0.15）。
// 规则：低落/无聊更想搭话（为正，提高触发）；疲惫/焦躁想少理（为负，降低触发）。
func (s *EmotionalState) ReplyBonus() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	h, e, c, b := s.Happiness, s.Energy, s.Calmness, s.Boredom

	var bonus float64
	if h < 0.4 {
		bonus += 0.06 // 低落，想被陪
	}
	if b > 0.6 {
		bonus += 0.08 // 无聊，主动搭话
	}
	if e < 0.35 {
		bonus -= 0.10 // 疲惫，少回省力
	}
	if c < 0.35 {
		bonus -= 0.06 // 焦躁，少理
	}

	if bonus > 0.15 {
		bonus = 0.15
	}
	if bonus < -0.15 {
		bonus = -0.15
	}
	return bonus
}
