package thinking

// crystal_history.go 琉璃的会话上下文装配。
//
// 统一聊天记录（database/messages.json → cachedMessages）是唯一的历史来源：
// 月华与琉璃共用同一份对话，琉璃被点名时从这里取最新 48 条作为自己的上下文，
// 不再只带最后一条用户消息。条数上限同时约束缓存保留量（maxCacheMessages）。
//
// 角色映射：琉璃自己的发言 → assistant；其余（用户发言、月华发言）→ user。
// 月华的发言补 `[用户: 月华]: ` 标记，避免被琉璃当成自己说过的话。

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// crystalHistoryMessages 取统一聊天记录里最新的 limit 条，转成琉璃的对话上下文。
// instruction 是当前这一轮的指令：它进入回合缓冲时已写入缓存，这里去掉尾部重复，
// 避免同一句话既作为历史又作为当前指令出现两次。
func crystalHistoryMessages(limit int, instruction string) []agentbase.Message {
	if limit <= 0 {
		return nil
	}
	cacheMu.Lock()
	records := append([]CachedMessage(nil), cachedMessages...)
	cacheMu.Unlock()
	if len(records) > limit {
		records = records[len(records)-limit:]
	}
	messages := make([]agentbase.Message, 0, len(records))
	for _, record := range records {
		if message, ok := crystalHistoryMessage(record); ok {
			messages = append(messages, message)
		}
	}
	if len(messages) == 0 || instruction == "" {
		return messages
	}
	last := messages[len(messages)-1]
	content, ok := last.Content.(string)
	if !ok || last.Role != "user" {
		return messages
	}
	_, wantBody := splitUserPrefix(strings.TrimSpace(instruction))
	_, body := splitUserPrefix(content)
	if body == wantBody && wantBody != "" {
		return messages[:len(messages)-1]
	}
	return messages
}

// crystalHistoryMessage 把一条缓存记录映射成一条模型消息；无可用正文时返回 false。
func crystalHistoryMessage(record CachedMessage) (agentbase.Message, bool) {
	text := strings.TrimSpace(record.Content)
	if record.Role == RoleAssistant {
		if isCrystalRecord(record, text) {
			text = strings.TrimSpace(memory.SplitConversationPrefix(text).Body)
			if text == "" {
				return agentbase.Message{}, false
			}
			return agentbase.Message{Role: "assistant", Content: text}, true
		}
		// 月华的发言归到用户侧：琉璃是另一个说话人，不能把姐姐的话当成自己的
		if text == "" {
			text = attachmentHint(record)
		}
		if text == "" {
			return agentbase.Message{}, false
		}
		return agentbase.Message{Role: "user", Content: memory.WithSpeakerPrefix(agentinfo.SpeakerLunar, text)}, true
	}
	if record.Role != RoleUser {
		return agentbase.Message{}, false
	}
	if text == "" {
		text = attachmentHint(record)
	}
	if text == "" {
		return agentbase.Message{}, false
	}
	// 历史里可能只存了 Sender 而正文没带前缀，补齐成统一的说话人格式
	if parts := memory.SplitConversationPrefix(text); strings.TrimSpace(parts.UserName) == "" &&
		strings.TrimSpace(record.Sender) != "" {
		text = memory.SpeakerPrefix(record.Sender) + text
	}
	return agentbase.Message{Role: "user", Content: text}, true
}

// isCrystalRecord 判断一条助手记录是否出自琉璃本人。
func isCrystalRecord(record CachedMessage, text string) bool {
	if strings.TrimSpace(record.Sender) == Crystal.SpeakerName {
		return true
	}
	return strings.TrimSpace(memory.SplitConversationPrefix(text).UserName) == Crystal.SpeakerName
}

// attachmentHint 无正文时给附件留一条占位说明，避免历史出现语义空洞。
func attachmentHint(record CachedMessage) string {
	for _, category := range record.Categories {
		switch category {
		case "image":
			return "[图片]"
		case "voice":
			return "[语音]"
		case "music":
			return "[音乐]"
		case "file":
			return "[文件]"
		}
	}
	return ""
}
