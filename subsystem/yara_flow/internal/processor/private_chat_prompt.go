package processor

import (
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
)

const privateFinalInstruction = "现在直接输出你要说的话。不要输出 JSON、工具名、思考过程或「名字：」前缀。"

// buildPrivateSystemPrompt 组装本地私聊的系统提示词。
// 助手人设与说话风格只来自配置文件，和群聊保持一致；这里只补充私聊场景与用户称呼。
// 段落保持短句、少规则，避免小模型被长段说明压垮。
func (bot *ChatBot) buildPrivateSystemPrompt() string {
	identity := bot.privateIdentitySnapshot()
	maxLen := 500
	if bot.config.Bot.MaxReplyLen > 0 {
		maxLen = bot.config.Bot.MaxReplyLen
	}

	parts := make([]string, 0, 8)
	parts = append(parts, config.RenderPersonaText())
	// 与主回复器共用同一份表达约束：长度、emoji、不许复述、不许带名字前缀都在 expression.Guide 里。
	replyGuide := expression.Guide(expression.GuideOptions{
		Scene:    expression.ScenePrivate,
		Style:    config.SelectReplyStyle(),
		MaxLen:   maxLen,
		MaxEmoji: -1,
	})
	parts = append(parts,
		fmt.Sprintf("【在场】现在是 %s。你正在和%s一对一私聊，称呼对方（用户）为“%s”；对方问你“该怎么称呼我”时，回答“我叫你%s”。对方说的每一句话都是对你说的，不需要判断是否插话，也不要提到群聊、其他人或 @。",
			time.Now().Format("2006-01-02 15:04:05"), identity.UserNickname, identity.UserAddress, identity.UserAddress),
		"【回复要求】"+replyGuide+" 先回应用户当前这句话，不要分点罗列，不要重复之前说过的句子。以【系统通知】开头的是后台事件，不是用户发言；需要时用你的口吻报备，不要把它当成用户的问题。",
		"【工具】需要查事实、看网页或做事时，先真的调用工具，拿到结果再回复；用户点名要某个工具时也必须真的调用，不能只口头答应。调用后用一两句话把实际结果告诉用户；只依据工具返回的内容回答，不要编造，也不要声称之前已经说过。消息里已经带了图片描述时，直接根据描述回答，不要说“正在分析”。普通寒暄和情绪回应直接用文字回复；只有用户明确要求等待时才调用 wait。调用 send_voice 后不要只回复“已设置为语音”或复述系统通知，仍要正常回答用户，最终文本会被合成语音。工具名和执行过程不要写进回复。",
	)
	if bot.emotionalState != nil {
		s := bot.emotionalState.ReplyStyle()
		parts = append(parts, fmt.Sprintf("【当前情绪】心情：%s；活力：%s；状态：%s；兴致：%s。可以用自然的语气体现，但不要逐字复述。",
			s.Mood, s.Vitality, s.State, s.Interest))
	}
	if bot.psycheProvider != nil && bot.psycheEnabled.Load() {
		if line := strings.TrimSpace(bot.psycheProvider.StatusContext()); line != "" {
			parts = append(parts, line)
		}
	}
	if extra := strings.TrimSpace(bot.config.LocalChat.ReplyPrompt); extra != "" {
		parts = append(parts, extra)
	}
	// 称呼放在最后强调，避免弱模型沿用了历史里的旧称呼。
	parts = append(parts, fmt.Sprintf("【称呼】本轮始终称呼用户为“%s”，不要使用历史里的旧称呼。", identity.UserAddress))
	return strings.Join(parts, "\n\n")
}

// buildPrivateBatchInput 把同一轮的多条入站消息拼成一条用户消息。
func buildPrivateBatchInput(batch []*privateChatInput) string {
	if len(batch) == 0 {
		return ""
	}
	if len(batch) == 1 {
		return strings.TrimSpace(batch[0].Content)
	}
	var lines []string
	for _, input := range batch {
		content := strings.TrimSpace(input.Content)
		if content == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[用户 %s] %s", time.UnixMilli(input.Message.Timestamp).Format("15:04:05"), content))
	}
	return strings.Join(lines, "\n")
}

// buildPrivateSteerInput 把一批 steer 合并为一条用户消息。
func buildPrivateSteerInput(inputs []*privateChatInput) string {
	if len(inputs) == 0 {
		return ""
	}
	var lines []string
	for index, input := range inputs {
		content := strings.TrimSpace(input.Content)
		if content == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[用户插话 %d/%d｜%s] %s",
			index+1, len(inputs),
			time.UnixMilli(input.Message.Timestamp).Format("15:04:05"),
			content))
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// buildPrivateWaitResult 构造 wait 工具返回内容。
func buildPrivateWaitResult(reason string, elapsed time.Duration, wakeReason string) string {
	switch wakeReason {
	case "user", "steer":
		return fmt.Sprintf("等待结束，实际等待 %s，期间收到了新的用户消息。请结合新消息继续。", elapsed.Round(time.Second))
	case "timeout":
		return fmt.Sprintf("等待超时，实际等待 %s，期间没有新的用户消息。请基于现有上下文继续。", elapsed.Round(time.Second))
	default:
		if reason != "" {
			return fmt.Sprintf("等待结束，实际等待 %s（原因：%s）。请继续。", elapsed.Round(time.Second), reason)
		}
		return fmt.Sprintf("等待结束，实际等待 %s。请继续。", elapsed.Round(time.Second))
	}
}
