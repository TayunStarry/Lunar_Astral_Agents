package thinking

// life_utterance.go 生活发言的投递出口。
//
// 生活链不直接依赖思维链：装配层把这两个入口注入 chain/life，
// 由这里统一完成「以月华名义推送前端 / 写入近期记忆」的语义。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// PushLunarUtterance 以月华名义推送一段文本到前端，并写入近期记忆。
func PushLunarUtterance(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	return pushAssistantContextFrom("", "text", text, "", false)
}

// RecordLunarUtterance 只把这段文本写入近期记忆，不推送前端。
//
// 用于交给通讯桥接发往群聊/好友的发言：外部已经收到，前端不再重复显示，
// 但月华自己要记得说过这句话。
func RecordLunarUtterance(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	recordAssistantContextFrom("", "text", memory.WithSpeakerPrefix(agentinfo.SpeakerLunar, text), "")
	persistConversation()
	return true
}
