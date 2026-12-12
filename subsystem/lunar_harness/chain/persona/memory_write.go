package persona

// memory_write.go 记忆写入路径。
//
// 聊天记录只写文本与资源句柄，图片本体与地址都不入库：
// 记忆库的图片分区只承载表情包，由内容管理界面维护，聊天里的图片不进入。
// 月华与琉璃的发言一律以 assistant 角色落库，归属各自的分区；
// 用户发言以 user 角色落库，归属发言人昵称。
// 窗口淘汰时只负责转换与入队；真正的写入由轮转管线异步完成，失败按队列重试。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// chatRecordFor 把一条消息转换成待入库记录，保留原始发言时间。
func chatRecordFor(message PostMessage, content string) (memory.ChatRecord, bool) {
	content = strings.TrimSpace(content)
	if content == "" {
		return memory.ChatRecord{}, false
	}
	speaker, role := memorySpeakerRole(message, content)
	return memory.ChatRecord{
		Speaker:   speaker,
		Role:      role,
		Content:   content,
		MessageID: message.ID,
		Timestamp: message.Timestamp,
	}, true
}

// memorySpeakerRole 计算一条消息的记忆归属与角色。
//
// 用户消息按正文里的用户前缀归属；前缀是月华 / 琉璃时说明这是人格自己的发言
// （系统代发、愿望提醒等），按 assistant 落库。人格消息优先使用消息上的 Speaker。
func memorySpeakerRole(message PostMessage, content string) (string, string) {
	prefixSender := strings.TrimSpace(memory.SplitConversationPrefix(content).UserName)
	switch message.Role {
	case RoleAssistant:
		speaker := strings.TrimSpace(message.Speaker)
		if speaker == "" {
			speaker = prefixSender
		}
		return speaker, memory.RoleAssistant
	case RoleUser:
		if prefixSender == agentinfo.SpeakerLunar || prefixSender == agentinfo.SpeakerCrystal {
			return prefixSender, memory.RoleAssistant
		}
		return prefixSender, memory.RoleUser
	default:
		return prefixSender, memory.RoleUser
	}
}
