package persona

// memory_write.go 记忆写入路径。
//
// 聊天记录只写文本与资源句柄，图片本体与地址都不入库：
// 记忆库的图片分区只承载表情包，由内容管理界面维护，聊天里的图片不进入。
// 月华与琉璃的发言一律以 assistant 角色落库，归属各自的分区；
// 用户发言以 user 角色落库，归属发言人昵称。
// 写入失败只记日志并跳过，绝不让一条记忆写失败卡住整轮对话。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// persistMemory 落一条消息正文，返回是否写入成功。
func persistMemory(message PostMessage, content string) bool {
	if strings.TrimSpace(content) == "" {
		return false
	}
	speaker, role := memorySpeakerRole(message, content)
	id, err := memory.StoreChatRecord(context.Background(), memory.ChatRecord{
		Speaker:   speaker,
		Role:      role,
		Content:   content,
		MessageID: message.ID,
	})
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆] 会话写入失败（已跳过本条正文）: %v", err)
		return false
	}
	// 正文为空（纯图片 / 纯引用等）时记忆库静默跳过，不计入写入数
	return id != ""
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
