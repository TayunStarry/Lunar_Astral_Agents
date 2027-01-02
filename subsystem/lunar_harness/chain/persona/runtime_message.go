package persona

// runtime_message.go 对话者运行时消息：全局共享的时间、当前人格的心情，
// 以及「与当前对话者」的记忆索引。
//
// 运行时消息是每轮唯一允许变化的系统侧状态：它排在稳定历史之后、本轮新消息之前，
// 只做索引与短状态，不塞正文；具体记忆由人格按需用 fetch_resources 主动检索。

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/prompts"
)

// turnPartnerValue 当前回合的对话者（最后一个真实用户、或空闲会话里的另一个人格）。
var turnPartnerValue atomic.Value

// setTurnPartner 记录当前回合的对话者；回合结束清空。
func setTurnPartner(speaker string) {
	turnPartnerValue.Store(strings.TrimSpace(speaker))
}

// currentTurnPartner 当前回合的对话者；不在回合内时为空。
func currentTurnPartner() string {
	speaker, _ := turnPartnerValue.Load().(string)
	return speaker
}

// lastConversationPartner 判定本轮对话者：本批最后一条真实用户发言的发言人。
//
// 月华 / 琉璃作为用户侧发言进入队列时同样算对话者（人格之间也适用同一套记忆索引）；
// 桌面提醒、点击互动与用户投喂是月华直接面对用户的运行时事件，对话者按真实用户计；
// 空闲唤醒与人格转发没有真实发言人，由调用方按「屋里只有另一个人格」补上。
func lastConversationPartner(messages []PostMessage) string {
	partner := ""
	for _, message := range messages {
		if message.Role != RoleUser {
			continue
		}
		if isPetDirectSource(message.Source) {
			partner = currentUserName()
			continue
		}
		if isInternalSource(message.Source) {
			continue
		}
		text := strings.TrimSpace(messageText(message))
		if text == "" {
			continue
		}
		if sender, _ := splitUserPrefix(text); sender != "" {
			partner = sender
		}
	}
	return partner
}

// buildRuntimeGlobalMessage 按 Markdown 分节渲染运行时消息。
//
// 状态固定为「现在的时间 / 当前人格的心情」，最后是当前对话者的记忆索引。
// 心情是人格属性，人格按本轮路由取。运行时消息只放短状态与索引，记忆正文按需检索。
func buildRuntimeGlobalMessage(persona string) PostMessage {
	var builder strings.Builder
	builder.WriteString(prompts.RuntimeStatus())
	builder.WriteString("\n")
	mood := emotion.SnapshotMood(persona)
	builder.WriteString("- ")
	builder.WriteString(personaSpeaker(persona))
	builder.WriteString("的心情: ")
	builder.WriteString(mood.Label)
	builder.WriteString(fmt.Sprintf("（强度 %.2f）", mood.Strength))
	if strings.TrimSpace(mood.Reason) != "" {
		builder.WriteString("，因为「")
		builder.WriteString(mood.Reason)
		builder.WriteString("」")
	}
	builder.WriteString("\n- 此刻的表达倾向: ")
	builder.WriteString(emotion.MoodSpeechHint(mood.Label))
	builder.WriteString("\n")
	// 统一生活状态引导：星月币余额、心情值、饱食度与对当前对话者的态度，
	// 月华与琉璃的行为、发言规划都与这份实时状态保持一致。
	partner := currentTurnPartner()
	attitude := ""
	if label, ok := emotion.AttitudeLabel(partner); ok {
		attitude = label
	}
	builder.WriteString(petstate.RuntimeGuidance(persona, partner, attitude, time.Now()))
	builder.WriteString("\n")
	if section := conversationPartnerSection(currentTurnPartner()); section != "" {
		builder.WriteString("\n\n")
		builder.WriteString(section)
	}
	return PostMessage{Role: RoleUser, Content: builder.String()}
}

// conversationPartnerSection 当前对话者的记忆索引：以往条数、最近一次与既有态度。
//
// 记忆库与该用户的记忆条目、或态度条目都没有时整段省略；有索引不等于有内容，
// 正文仍要人格自己按关键词检索，避免把统计数字当成事实。
// 月华与琉璃之间只给记忆索引，不渲染「感觉」：人格之间的关系由人格设定表达，
// 不由用户态度表推断。
func conversationPartnerSection(speaker string) string {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return ""
	}
	personaPartner := personaOfSpeaker(speaker) != ""
	stat, hasMemory := speakerMemoryStat(speaker)
	attitude := partnerAttitude(speaker)
	if !hasMemory && attitude == "" {
		return ""
	}
	lines := []string{"## 与当前对话者", "- 当前对话者: " + speaker}
	if hasMemory {
		line := "- 记忆索引: 之前与对方有 " + strconv.Itoa(stat.Records) + " 条对话记录"
		if stat.LastTimestamp > 0 {
			line += "，最近一条发言在 " + time.Unix(stat.LastTimestamp, 0).Format(memoryHintTimeLayout)
		}
		lines = append(lines, line)
	} else {
		lines = append(lines, "- 记忆索引: 记忆库里还没有与对方相关的记录")
	}
	if !personaPartner {
		if hasMemory {
			if impression, ok := speakerImpression(speaker); ok {
				lines = append(lines, "- 之前聊过的印象（大致参考，细节以记忆检索为准）: "+impression.Impression)
			} else {
				memory.RequestUserImpressionRefresh(speaker)
			}
		}
		if attitude != "" {
			lines = append(lines, "- 你对对方的感觉: "+attitude)
		} else {
			lines = append(lines, "- 你对对方的感觉: 还没形成明确印象")
		}
	}
	lines = append(lines, "- 以上只是索引，不是记忆正文；想回忆具体的事，用 fetch_resources 的 memory 模式按关键词检索。查不到就说记不清，不要编。")
	return strings.Join(lines, "\n")
}

// partnerAttitude 当前对话者的态度评价；人格之间不渲染态度。
func partnerAttitude(speaker string) string {
	if personaOfSpeaker(speaker) != "" {
		return ""
	}
	return emotion.AttitudeSentence(speaker)
}

// speakerMemoryStat 读取发言人统计；记忆库未就绪时按「没有索引」处理。
func speakerMemoryStat(speaker string) (memory.SpeakerMemory, bool) {
	if !ensureMemoryReady() {
		return memory.SpeakerMemory{}, false
	}
	return memory.SpeakerMemoryStat(speaker)
}

// speakerImpression 读取当前对话者的粗略印象缓存；没有则返回 false。
func speakerImpression(speaker string) (memory.UserImpression, bool) {
	if !ensureMemoryReady() {
		return memory.UserImpression{}, false
	}
	return memory.GetUserImpression(speaker)
}
