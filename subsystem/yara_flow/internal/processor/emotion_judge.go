package processor

import (
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/personality"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/reply"
	"YaraFlow/internal/processor/types"
)

// emotionJudgeContext 情绪判官需要的上下文。
type emotionJudgeContext struct {
	Transcript string
	Scene      string
	TargetID   string
	TargetName string
}

// observeEmotion 回复完成后异步判断这一轮的心情变化。
func (bot *ChatBot) observeEmotion(traceID string, message *platform.Message, jc emotionJudgeContext, userText, replyText string) {
	if bot == nil || bot.emotionalState == nil {
		return
	}

	initiator := "user"
	if message != nil && message.IsSystemEvent {
		initiator = "self"
	}

	go func() {
		if bot.emotionLLMProvider != nil {
			j, err := personality.JudgeEmotion(bot.emotionLLMProvider, personality.JudgeInput{
				Initiator:  initiator,
				TargetID:   jc.TargetID,
				TargetName: jc.TargetName,
				Scene:      jc.Scene,
				Transcript: jc.Transcript,
				UserText:   userText,
				ReplyText:  replyText,
			})
			if err == nil && j != nil {
				// 无变化或把握过低（<0.2）丢弃；0.2~0.5 只记时间线，不进对话。
				if j.IsNoop() || j.Confidence < 0.2 {
					return
				}
				bot.applyEmotionJudgment(traceID, message, initiator, jc, j)
				return
			}
			if err != nil {
				logger.WithTrace(traceID).Warnw("[情绪] 模型判断失败，回退规则", "error", err)
			}
		}
		bot.applyEmotionFallback(traceID, message, userText)
	}()
}

// applyEmotionJudgment 应用模型判断并落库。
func (bot *ChatBot) applyEmotionJudgment(traceID string, message *platform.Message, initiator string, jc emotionJudgeContext, j *personality.EmotionJudgment) {
	outcome := bot.emotionalState.ApplyJudgment(*j)
	if !outcome.Applied {
		return
	}
	at := time.Now()
	bot.emotionalState.SetLastReason(j.Reason, j.Confidence, at)

	if bot.emotionStore != nil {
		if err := bot.emotionStore.Save(bot.emotionalState); err != nil {
			logger.WithTrace(traceID).Warnw("[情绪] 保存失败", "error", err)
		}
	}

	groupID, groupName := "", ""
	personID, personName := jc.TargetID, jc.TargetName
	if message != nil {
		groupID = message.GroupID
		groupName = message.GroupName
	}
	if bot.emotionTimeline != nil {
		h, _, _, _, _, _ := bot.emotionalState.GetDimensions()
		if _, err := bot.emotionTimeline.Add(personality.EmotionTimelineEntry{
			GroupID:    groupID,
			GroupName:  groupName,
			PersonID:   personID,
			PersonName: personName,
			Initiator:  initiator,
			Kind:       "judge",
			Mood:       h,
			Delta:      outcome.MoodDelta,
			Confidence: j.Confidence,
			Minor:      outcome.Minor,
			Reason:     j.Reason,
			CreatedAt:  at,
		}); err != nil {
			logger.WithTrace(traceID).Warnw("[情绪] 写时间线失败", "error", err)
		}
	}

	if j.MoodDelta <= -3 && initiator == "user" && personName != "" && bot.eventStore != nil {
		group := groupName
		if group == "" {
			group = groupID
		}
		if err := bot.eventStore.AddEvent(personality.EmotionEvent{
			Kind:       "upset",
			PersonName: personName,
			GroupName:  group,
			Snippet:    strings.TrimSpace(j.Reason),
			Emotion:    bot.emotionalState.MoodLabel(),
		}); err != nil {
			logger.WithTrace(traceID).Warnw("[情绪] 记录事件失败", "error", err)
		}
	}
}

// applyEmotionFallback 模型不可用时的关键词兜底。
func (bot *ChatBot) applyEmotionFallback(traceID string, message *platform.Message, userText string) {
	effects := personality.DetectEmotionEffects(userText)
	bot.emotionalState.UpdateMany(effects)
	if bot.emotionStore != nil {
		if err := bot.emotionStore.Save(bot.emotionalState); err != nil {
			logger.WithTrace(traceID).Warnw("[情绪] 兜底保存失败", "error", err)
		}
	}
	if message == nil || bot.eventStore == nil {
		return
	}
	for _, e := range effects {
		if e.Trigger != personality.TriggerCriticized || message.SenderName == "" {
			continue
		}
		group := message.GroupName
		if group == "" {
			group = message.GroupID
		}
		if err := bot.eventStore.AddEvent(personality.EmotionEvent{
			Kind:       "conflict",
			PersonName: message.SenderName,
			GroupName:  group,
			Platform:   message.Platform,
			Snippet:    strings.TrimSpace(userText),
			Emotion:    bot.emotionalState.MoodLabel(),
		}); err != nil {
			logger.WithTrace(traceID).Warnw("[情绪] 记录冲突失败", "error", err)
		}
	}
}

// ObserveSelfSpeak 心灵主动发言成功后的观察入口。
func (bot *ChatBot) ObserveSelfSpeak(groupID, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	msg := &platform.Message{GroupID: groupID, IsSystemEvent: true}
	bot.observeEmotion("", msg, emotionJudgeContext{Scene: "群聊"}, "", text)
}

// buildJudgeScene 组装场景与出现过的成员名单（昵称#QQ尾号）。
func buildJudgeScene(message *platform.Message, msgs []llm.ChatMessage) string {
	if message == nil {
		return ""
	}
	if message.GroupID == "" {
		return "私聊"
	}
	scene := "群聊"
	if name := strings.TrimSpace(message.GroupName); name != "" {
		scene = fmt.Sprintf("群聊「%s」", name)
	}

	seen := make(map[string]bool)
	members := make([]string, 0, 12)
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "assistant" {
			continue
		}
		_, name, _ := reply.ParseChatLine(m.Content)
		name = strings.TrimSuffix(strings.TrimSpace(name), "(你)")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if id := platform.LookupUser(message.GroupID, name); id != "" {
			members = append(members, name+"#"+tailID(id, 4))
		} else {
			members = append(members, name)
		}
		if len(members) >= 12 {
			break
		}
	}
	if len(members) > 0 {
		scene += "；成员：" + strings.Join(members, "、")
	}
	return scene
}

// resolveReplyTarget 找出她这一轮实际回复的人。
func resolveReplyTarget(msgs []llm.ChatMessage, speakers map[string]chat.MessageSpeaker, decision *types.DecisionResult, message *platform.Message) (string, string) {
	targetID := ""
	if decision != nil {
		targetID = strings.Trim(strings.TrimSpace(decision.TargetMessageID), "[]")
	}

	if targetID != "" {
		if sp, ok := speakers[targetID]; ok {
			if sp.SenderID != "" {
				return sp.SenderID, sp.SenderName
			}
			if sp.SenderName != "" {
				return "", sp.SenderName
			}
		}
		for _, m := range msgs {
			if id, sender, _ := reply.ParseChatLine(m.Content); id == targetID && sender != "" {
				return "", strings.TrimSuffix(sender, "(你)")
			}
		}
	}

	if id, sender, _ := reply.LastChatLine(msgs); id != "" {
		if sp, ok := speakers[id]; ok {
			if sp.SenderID != "" {
				return sp.SenderID, sp.SenderName
			}
			if sp.SenderName != "" {
				return "", sp.SenderName
			}
		}
		return "", strings.TrimSuffix(sender, "(你)")
	}

	if message != nil {
		return message.SenderID, message.SenderName
	}
	return "", ""
}

// renderJudgeTranscript 把与回复器同源的聊天记录改写成带身份标注的判官上下文。
func renderJudgeTranscript(msgs []llm.ChatMessage, speakers map[string]chat.MessageSpeaker, targetID, targetName string, isGroup bool, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 3000
	}
	lines := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			if strings.Contains(m.Content, "未读消息") {
				lines = append(lines, "--- 以下是本轮未读消息 ---")
			}
			continue
		}

		id, parsedName, body := reply.ParseChatLine(m.Content)
		if body == "" {
			body = strings.TrimSpace(m.Content)
		}
		if m.Role == "assistant" {
			lines = append(lines, "[你] "+body)
			continue
		}

		senderID, senderName := "", parsedName
		if sp, ok := speakers[id]; ok {
			if sp.SenderID != "" {
				senderID = sp.SenderID
			}
			if sp.SenderName != "" {
				senderName = sp.SenderName
			}
		}
		senderName = strings.TrimSuffix(strings.TrimSpace(senderName), "(你)")

		isTarget := false
		if targetID != "" && senderID != "" {
			isTarget = senderID == targetID
		} else if targetName != "" && senderName != "" {
			isTarget = senderName == targetName
		}
		if !isGroup {
			isTarget = true
		}

		tag := "[群友"
		if isTarget {
			tag = "[对方"
		}
		label := senderName
		if senderID != "" {
			label = senderName + "#" + tailID(senderID, 4)
		}
		if label == "" {
			lines = append(lines, tag+"] "+body)
		} else {
			lines = append(lines, tag+"·"+label+"] "+body)
		}
	}

	total := 0
	start := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		n := len([]rune(lines[i])) + 1
		if total+n > maxChars && total > 0 {
			break
		}
		total += n
		start = i
	}
	return strings.Join(lines[start:], "\n")
}

func tailID(id string, n int) string {
	r := []rune(id)
	if len(r) <= n {
		return id
	}
	return string(r[len(r)-n:])
}
