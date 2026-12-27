package persona

// user_text.go 记录最新用户发言与发送者，供生活体系更新心情/情感使用。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func rememberUserUtterance(content any) {
	text := strings.TrimSpace(messageText(PostMessage{Role: RoleUser, Content: content}))
	if text == "" {
		return
	}
	lastUserTextMu.Lock()
	lastUserText = text
	lastUserTextMu.Unlock()
}

// latestUserUtterance 优先取内存值；为空时从近期对话缓存倒序恢复。
func latestUserUtterance() string {
	lastUserTextMu.Lock()
	text := strings.TrimSpace(lastUserText)
	lastUserTextMu.Unlock()
	if text != "" {
		return text
	}
	cacheMu.Lock()
	records := append([]CachedMessage(nil), cachedMessages...)
	cacheMu.Unlock()
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Role != RoleUser {
			continue
		}
		content := strings.TrimSpace(records[i].Content)
		if content == "" {
			continue
		}
		_, body := splitUserPrefix(content)
		if strings.TrimSpace(body) != "" {
			return strings.TrimSpace(body)
		}
		return content
	}
	return ""
}

// recentAffectionRounds 汇总最近若干轮「用户发言 + 人格回应」，按角色分组交给生活阶段逐人评估。
//
// 只收成对完整的轮次：没有回应的发言不构成情感交互；无发送者名的发言（如系统上下文）也跳过。
// 回应所属人格记在 Round.Persona 上：心情按人格各自演化，态度（对用户的情感认知）仍是共享的一份。
func recentAffectionRounds() []emotion.Round {
	cacheMu.Lock()
	records := append([]CachedMessage(nil), cachedMessages...)
	cacheMu.Unlock()

	rounds := make([]emotion.Round, 0, maxCacheMessages)
	perUser := make(map[string]int)
	reply := ""
	replyPersona := ""
	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if record.Role == RoleAssistant {
			if reply == "" {
				reply = strings.TrimSpace(record.Content)
				replyPersona = personaOfSender(record.Sender)
			}
			continue
		}
		if reply == "" {
			continue
		}
		sender, body := splitUserPrefix(record.Content)
		if sender == "" {
			sender = strings.TrimSpace(record.Sender)
		}
		body = strings.TrimSpace(body)
		if sender == "" {
			// 工具产物等无法识别身份的用户侧内容，不打断配对
			continue
		}
		// 这段回应已被这条发言占用，无论是否计入窗口都要消费掉，避免配错到更早的发言
		roundReply := reply
		roundPersona := replyPersona
		reply = ""
		replyPersona = ""
		if body == "" || perUser[sender] >= affectionRoundWindow {
			continue
		}
		perUser[sender]++
		rounds = append(rounds, emotion.Round{
			Key:       record.ID,
			UserName:  sender,
			UserText:  body,
			ReplyText: roundReply,
			Persona:   roundPersona,
		})
	}
	// 扫描自新到旧，翻转为时间顺序，使每个角色的窗口末尾是最新一轮。
	for left, right := 0, len(rounds)-1; left < right; left, right = left+1, right-1 {
		rounds[left], rounds[right] = rounds[right], rounds[left]
	}
	return rounds
}

// personaOfSender 缓存记录的发送者 → 人格标识；空发送者是月华。
func personaOfSender(sender string) string {
	if strings.TrimSpace(sender) == agentinfo.SpeakerCrystal {
		return PersonaCrystal
	}
	return PersonaLunar
}
