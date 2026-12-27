package life

// event_topic.go 不触发新事件时的「话题延续」通道。
//
// 非饭点随机事件每回合先掷一次；没有新事件时，再按独立概率决定是否
// 给出一次「接着上一轮聊」的运行时提示。它不生成正文、不写记忆，
// 也不改变下一次事件的安静压力与冷却。

import (
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// TopicContinueChance 没有新事件时，转入话题延续的条件概率。
	// 与基础事件概率独立：新事件 0.34；没有新事件的 0.66 里，
	// 约 0.40 转为延续提示，剩余约 0.60 保持自然留白。
	TopicContinueChance = 0.40
	// topicContinueCooldown 两次话题延续提示之间的最短间隔。
	topicContinueCooldown = 15 * time.Minute
	// topicFreshness 超过这个时间没有事件 / 延续提示，就不再强行「接着上一轮」。
	topicFreshness = 90 * time.Minute
	// topicAnchorFreshness 最近事件在这个时间内，才把它的标题 / 由头作为参考。
	topicAnchorFreshness = 45 * time.Minute
)

// MaybeTopicContinuation 在不触发新事件时，按概率给出一次话题延续提示。
//
// 只有「月华 ↔ 琉璃」的互动回合有资格；必须有最近的事件或延续提示，
// 且超过新鲜度后不再强行续接。返回 nil 表示这一轮自然留白。
func MaybeTopicContinuation(now time.Time, persona, partner string) *TopicContinuation {
	if !isPersonaPair(persona, partner) {
		return nil
	}

	mu.Lock()
	defer mu.Unlock()

	last := state.Event.LastAt
	if state.Event.LastContinueAt > last {
		last = state.Event.LastContinueAt
	}
	if last <= 0 {
		return nil
	}
	lastAt := time.Unix(last, 0)
	if now.Sub(lastAt) > topicFreshness {
		return nil
	}
	if state.Event.LastContinueAt > 0 {
		if now.Sub(time.Unix(state.Event.LastContinueAt, 0)) < topicContinueCooldown {
			return nil
		}
	}
	if eventRandFloat() >= TopicContinueChance {
		return nil
	}

	continuation := &TopicContinuation{At: now.Unix()}
	if state.Event.LastAt > 0 && now.Sub(time.Unix(state.Event.LastAt, 0)) <= topicAnchorFreshness {
		continuation.AnchorTitle = state.Event.LastTitle
		continuation.AnchorLead = state.Event.LastLead
	}
	state.Event.LastContinueAt = now.Unix()
	eventStateDirty = true
	return continuation
}

// isPersonaPair 判断两个称呼是否恰好是不同的人格。
func isPersonaPair(persona, partner string) bool {
	left := personaIDOf(persona)
	right := personaIDOf(partner)
	return left != "" && right != "" && left != right
}

// personaIDOf 人格标识或说话人名 → 人格标识。
func personaIDOf(value string) string {
	switch strings.TrimSpace(value) {
	case agentinfo.PersonaLunar, agentinfo.SpeakerLunar:
		return agentinfo.PersonaLunar
	case agentinfo.PersonaCrystal, agentinfo.SpeakerCrystal:
		return agentinfo.PersonaCrystal
	default:
		return ""
	}
}
