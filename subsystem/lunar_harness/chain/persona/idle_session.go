package persona

// idle_session.go 空闲会话：生活链叫醒一个人格，人格之间自然接话。
//
// 生活链只负责在长时间空闲时唤醒一个人格；被唤醒的人格在自己的回合里按人设与
// 心情决定做什么、和谁说什么。她说完后，本轮终稿会作为对方的用户消息触发对方
// 的回合，对方可以执行工具、也可以只是回应。一次空闲会话最多往一来一回两次，
// 之后把时间交还给空闲计时，避免两个人格无限互相接话。
//
// 这些唤醒与转发消息只进入模型上下文，不写前端聊天记录、不写记忆库：
// 用户看到的是人格自己说出来的终稿，看不到「轮到你了」这类调度提示。

import (
	"strings"
	"sync"
	"sync/atomic"

	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/devmode"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// idleSource 生活链空闲唤醒消息的来源标记。
	idleSource = "idle"
	// peerSource 人格之间转发回合的来源标记。
	peerSource = "peer"
	// lifeEventSource 生活事件决策卡的来源标记：只进本轮模型上下文，
	// 不广播、不归档、不写记忆库。
	lifeEventSource = "life_event"
	// lifeEventBubbleSource 生活事件场景气泡（开场 / 行动结果）的来源标记：写入共享历史并展示到前端，
	// 无发送者用户名，轮转入库时按空分区自动遗弃。
	lifeEventBubbleSource = "life_event_bubble"
	// lifeTopicSource 生活话题延续提示的来源标记：与事件一样只进本轮上下文。
	lifeTopicSource = "life_topic"
	// petReminderSource 桌面悬浮窗时间提醒的运行时消息来源标记：
	// 告诉月华此刻的时段与用户状态，由月华直接对用户开口；只进本轮上下文，不广播前端。
	petReminderSource = "pet_reminder"
	// petInteractionSource 桌面悬浮窗「摸摸头」等亲近互动的运行时消息来源标记：
	// 告诉月华用户隔着桌宠做了什么，由月华直接回应用户；只进本轮上下文，不广播前端。
	petInteractionSource = "pet_interaction"
	// petFeedingSource 桌面小卖铺用户投喂的运行时消息来源标记：
	// 告诉月华用户投喂了什么食物以及吃下后的感受，由月华直接回应用户；只进本轮上下文，不广播前端。
	petFeedingSource = "pet_feeding"
	// lifeDiarySource 生活事件完成后的日记任务来源标记：
	// 真实事件账本记录只作为临时运行时消息传给对应人格，不进入上下文历史、不写记忆、不广播。
	lifeDiarySource = "life_diary"
	// idleEventPeerReplies 一次生活事件决策后允许对方回应的次数：
	// 行动者决定后自然发言，再把这一轮交给对方自然回应一次。
	idleEventPeerReplies = 1
	// idlePeerTurns 一次空闲唤醒后允许的接话次数：
	// 发起者请求 → 接手者完成并回应 → 发起者回应，共两次转发。
	idlePeerTurns = 2
)

var (
	idleMu        sync.Mutex
	idleActive    bool
	idleEvent     bool
	idleAddressed string
	idleRemaining int
	// realInboundSeq 非空闲消息的到达序号：回合进行中若有真实消息进来，
	// 本轮终稿就不再转给对方，避免空闲会话抢在真实用户前面继续接话。
	realInboundSeq atomic.Uint64
)

// EnqueueIdleTurn 唤醒指定人格，开始一次空闲会话。
func EnqueueIdleTurn(persona string) {
	if devmode.Enabled() {
		return
	}
	persona = normalizePersona(persona)
	idleMu.Lock()
	idleActive = true
	idleEvent = false
	idleAddressed = persona
	idleRemaining = idlePeerTurns
	idleMu.Unlock()

	enqueueInternal(PostMessage{
		Role:        RoleUser,
		Source:      idleSource,
		Persona:     persona,
		ContextOnly: true,
		Content:     idleWakeText(persona),
	})
}

// EnqueueLifeEventTurn 触发一次生活事件决策：指定行动者先看到开场气泡（如有）
// 与私有决策卡，在自己的回合里用 life_choose_action 选择行动并自然发言；
// 行动者说完后只转发一次给对方做自然回应，随后结束本次事件会话。
func EnqueueLifeEventTurn(turn life.EventTurn) {
	if devmode.Enabled() {
		return
	}
	persona := normalizePersona(turn.Actor)
	hasDecision := strings.TrimSpace(turn.Decision) != ""
	idleMu.Lock()
	if hasDecision {
		idleActive = true
		idleEvent = true
		idleAddressed = persona
		idleRemaining = idleEventPeerReplies
	} else {
		idleActive = false
		idleEvent = false
		idleAddressed = ""
		idleRemaining = 0
	}
	idleMu.Unlock()

	if strings.TrimSpace(turn.Bubble) != "" {
		if bubbleID, created := ensureLifeEventBubble(turn.Bubble); bubbleID != "" && created {
			enqueueInternal(PostMessage{
				Role:    RoleUser,
				Source:  lifeEventBubbleSource,
				Persona: persona,
				ID:      bubbleID,
				Content: turn.Bubble,
			})
		}
	}
	if hasDecision {
		enqueueInternal(PostMessage{
			Role:        RoleUser,
			Source:      lifeEventSource,
			Persona:     persona,
			ContextOnly: true,
			Content:     turn.Decision,
			DecisionID:  turn.DecisionID,
		})
	}
}

// EnqueueLifeDiaryTurn 把已完成事件的真实账本记录交给指定人格写日记。
//
// 该消息只在对应人格的日记回合里作为临时运行时消息使用，不进入上下文历史。
func EnqueueLifeDiaryTurn(persona, record string) bool {
	if devmode.Enabled() {
		return false
	}
	persona = normalizePersona(persona)
	enqueueInternal(PostMessage{
		Role:        RoleUser,
		Source:      lifeDiarySource,
		Persona:     persona,
		ContextOnly: true,
		Content:     record,
	})
	return true
}

// hasLifeEventMessage 本批消息是否携带生活事件决策上下文或场景气泡。
func hasLifeEventMessage(messages []PostMessage) bool {
	for _, message := range messages {
		if message.Source == lifeEventSource || message.Source == lifeEventBubbleSource {
			return true
		}
	}
	return false
}

// isIdleBatch 本批消息是否全部来自空闲唤醒 / 人格转发 / 生活事件与话题延续。
// 桌面提醒、点击互动与投喂是月华与用户的对话，不属于两个人格之间的空闲会话批次。
func isIdleBatch(messages []PostMessage) bool {
	if len(messages) == 0 {
		return false
	}
	for _, message := range messages {
		switch message.Source {
		case idleSource, peerSource, lifeEventSource, lifeEventBubbleSource, lifeTopicSource:
		default:
			return false
		}
	}
	return true
}

// isInternalSource 判断来源是否属于只进入模型上下文的调度消息。
func isInternalSource(source string) bool {
	return source == idleSource || source == peerSource || source == lifeEventSource || source == lifeEventBubbleSource ||
		source == lifeTopicSource || source == petReminderSource || source == petInteractionSource ||
		source == petFeedingSource || source == lifeDiarySource
}

// forwardToPeer 把本回合交给另一个人格；没有剩余接话额度时返回 false。
func forwardToPeer(speaker, text string) bool {
	if devmode.Enabled() {
		return false
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	idleMu.Lock()
	if !idleActive || idleAddressed != speaker || idleRemaining <= 0 {
		idleMu.Unlock()
		return false
	}
	target := otherPersona(speaker)
	idleAddressed = target
	idleRemaining--
	idleMu.Unlock()

	enqueueInternal(PostMessage{
		Role:        RoleUser,
		Source:      peerSource,
		Persona:     target,
		ContextOnly: true,
		Content:     peerNudgeText(personaSpeaker(speaker), personaSpeaker(target), text),
	})
	return true
}

// isEventSession 当前空闲会话是否属于生活事件决策后的对话。
func isEventSession() bool {
	idleMu.Lock()
	defer idleMu.Unlock()
	return idleEvent
}

// endIdleSession 结束当前空闲会话（真实消息到达或本回合没有产出时调用）。
func endIdleSession() {
	idleMu.Lock()
	idleActive = false
	idleEvent = false
	idleAddressed = ""
	idleRemaining = 0
	idleMu.Unlock()
}

// enqueueInternal 只写入未读队列，不广播前端、不写近期记忆。
func enqueueInternal(message PostMessage) {
	if devmode.Enabled() {
		return
	}
	if message.Role == RoleUser && message.ID == "" {
		message.ID = newID()
	}
	unreadMu.Lock()
	unreadContext = append(unreadContext, message)
	unreadMu.Unlock()
}

// idleWakeText 空闲唤醒的运行时状态：说明此刻只有两个人格在，不规定说什么。
//
// 明确「屋里只有你和对方」，避免模型顺着上一段真实用户聊天继续对用户说话。
func idleWakeText(persona string) string {
	return "（现在是空闲时间，没有新的消息。屋里只有你和" + peerSpeaker(persona) + "。）"
}

// peerNudgeText 对方说完后的运行时状态：显式带上说话人与对方刚才的原话，
// 避免共享 assistant 历史被误读成自己上一轮的发言。
func peerNudgeText(speaker, listener, text string) string {
	return "（" + speaker + "刚对你说完：「" + strings.TrimSpace(text) + "」。现在轮到你以" + listener + "的身份接话；上面这句是" + speaker + "说的，不是你自己说的。）"
}

// normalizePersona 非法人格回退到月华。
func normalizePersona(persona string) string {
	if persona == PersonaCrystal {
		return PersonaCrystal
	}
	return PersonaLunar
}

// otherPersona 另一个人格。
func otherPersona(persona string) string {
	if persona == PersonaCrystal {
		return PersonaLunar
	}
	return PersonaCrystal
}

// peerSpeaker 另一个人格的称呼。
func peerSpeaker(persona string) string {
	if persona == PersonaCrystal {
		return agentinfo.SpeakerLunar
	}
	return agentinfo.SpeakerCrystal
}
