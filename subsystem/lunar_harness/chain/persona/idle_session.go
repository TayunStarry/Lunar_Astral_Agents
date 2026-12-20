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

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// idleSource 生活链空闲唤醒消息的来源标记。
	idleSource = "idle"
	// peerSource 人格之间转发回合的来源标记。
	peerSource = "peer"
	// lifeEventSource 生活事件运行时上下文的来源标记：只进本轮模型上下文，
	// 不广播、不归档、不写记忆库。
	lifeEventSource = "life_event"
	// lifeTopicSource 生活话题延续提示的来源标记：与事件一样只进本轮上下文。
	lifeTopicSource = "life_topic"
	// petReminderSource 桌面悬浮窗时间提醒的内部调度消息来源标记：
	// 以琉璃身份提示月华做出关心反应，只进本轮上下文，不广播前端。
	petReminderSource = "pet_reminder"
	// petInteractionSource 桌面悬浮窗「摸摸头」等亲近互动的内部提示来源标记：
	// 同样以琉璃身份提示月华自然回应，只进本轮上下文，不广播前端。
	petInteractionSource = "pet_interaction"
	// wishDueSource 心愿到期提醒的内部调度来源标记：
	// 以琉璃身份提醒月华关注到期愿望，只进本轮上下文，不写记忆、不广播。
	wishDueSource = "wish_due"
	// idlePeerTurns 一次空闲唤醒后允许的接话次数：
	// 发起者请求 → 接手者完成并回应 → 发起者回应，共两次转发。
	idlePeerTurns = 2
)

var (
	idleMu        sync.Mutex
	idleActive    bool
	idleAddressed string
	idleRemaining int
	// realInboundSeq 非空闲消息的到达序号：回合进行中若有真实消息进来，
	// 本轮终稿就不再转给对方，避免空闲会话抢在真实用户前面继续接话。
	realInboundSeq atomic.Uint64
)

// EnqueueIdleTurn 唤醒指定人格，开始一次空闲会话。
func EnqueueIdleTurn(persona string) {
	persona = normalizePersona(persona)
	idleMu.Lock()
	idleActive = true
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

// isIdleBatch 本批消息是否全部来自空闲唤醒或人格转发。
func isIdleBatch(messages []PostMessage) bool {
	if len(messages) == 0 {
		return false
	}
	for _, message := range messages {
		if !isInternalSource(message.Source) {
			return false
		}
	}
	return true
}

// isInternalSource 判断来源是否属于只进入模型上下文的调度消息。
func isInternalSource(source string) bool {
	return source == idleSource || source == peerSource || source == lifeEventSource || source == lifeTopicSource ||
		source == petReminderSource || source == petInteractionSource || source == wishDueSource
}

// forwardToPeer 把本回合交给另一个人格；没有剩余接话额度时返回 false。
func forwardToPeer(speaker, text string) bool {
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
	if idleRemaining <= 0 {
		idleActive = false
	}
	idleMu.Unlock()

	enqueueInternal(PostMessage{
		Role:        RoleUser,
		Source:      peerSource,
		Persona:     target,
		ContextOnly: true,
		Content:     peerNudgeText(personaSpeaker(speaker)),
	})
	return true
}

// endIdleSession 结束当前空闲会话（真实消息到达或本回合没有产出时调用）。
func endIdleSession() {
	idleMu.Lock()
	idleActive = false
	idleAddressed = ""
	idleRemaining = 0
	idleMu.Unlock()
}

// enqueueInternal 只写入未读队列，不广播前端、不写近期记忆。
func enqueueInternal(message PostMessage) {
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

// peerNudgeText 对方说完后的运行时状态：内容由前面那条发言承载。
func peerNudgeText(speaker string) string {
	return "（" + speaker + "刚对你说完。）"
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
