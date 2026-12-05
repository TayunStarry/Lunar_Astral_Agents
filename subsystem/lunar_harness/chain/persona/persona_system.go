package persona

// persona_system.go B 站回帖与消息桥接。
//
// B 站消息从这里进入未读队列：正文带说话人前缀，路由由 Persona 字段决定。

import (
	"strings"

	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// EnqueueBilibiliMessage 把一条 B 站消息转成未读消息。
//
// 固定交给月华（它们是他人对月华的回复），只保留消息本体与回帖坐标，
// 不携带对方原评论、视频标题等关联上下文。
func EnqueueBilibiliMessage(message life.BiliMessage) bool {
	body := strings.TrimSpace(message.Body)
	if body == "" {
		// 空正文视为已处理，避免卡住队列
		return true
	}
	target := message.Target
	// 发言人取自 B 站消息中心给出的真实昵称；生活系统已保证非空。
	user := strings.TrimSpace(message.User)
	EnqueueMessage(PostMessage{
		Role:        RoleUser,
		Content:     memory.WithSpeakerPrefix(user, body),
		Persona:     agentinfo.PersonaLunar,
		ReplyTarget: &target,
		Source:      "bilibili",
	})
	return true
}

// postBiliReplies 把本回合终稿发回带坐标的评论位置。
//
// 对外平台用干净正文（不带 `[用户: 月华]: ` 前缀），前端与语音仍用标注正文。
func postBiliReplies(messages []PostMessage, text string) {
	body := strings.TrimSpace(memory.SplitConversationPrefix(text).Body)
	if body == "" {
		return
	}
	for _, message := range messages {
		if message.ReplyTarget == nil {
			continue
		}
		life.QueueBiliReply(*message.ReplyTarget, body)
	}
}
