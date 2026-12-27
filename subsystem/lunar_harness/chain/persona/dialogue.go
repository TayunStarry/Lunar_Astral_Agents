package persona

import (
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// newDialogueRole 创建对话者角色
func newDialogueRole() *DialogueRole {
	builder := newModelBuilder(Dialogue.AgentID, Dialogue.SystemPrompt(), Dialogue.Role, maxCacheMessages)
	builder.ArchiveDiscarded = true
	return &DialogueRole{ModelBuilder: builder}
}

// generateDialogue 生成聊天对话（一次应答周期的入口）
func (role *DialogueRole) generateDialogue(cache *ChatCache) {
	stateMu.Lock()
	lastFailure = ""
	stateMu.Unlock()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.Error(lunarCoreModule, "["+Dialogue.Role+"] 应答周期异常: %v", recovered)
			stateMu.Lock()
			lastFailure = fmt.Sprintf("内部异常: %v", recovered)
			stateMu.Unlock()
		}
	}()
	role.runToolLoop(cache)
}

// speakAssistantText 推送模型「边说边调工具」时产出的正文。
//
// 这段文本是模型真实说出的话，不是按台词池拼装的快速应答：走 TTS 合成语音。
// auto=true 只表示「这是本轮尚未收尾的旁白」——QQ 桥接据此不置 responseStarted、
// 不消费群 @ 回执与引用候选，把一次性份额留给终稿；否则中间正文一推送就会提前
// 释放应答份额，队列里的下一个请求可能顶替 currentTarget，终稿就会投错会话。
func (role *DialogueRole) speakAssistantText(content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	audio := synthesizeSpeechFor(role.Persona, cleanTextForTTS(content))
	// 中间正文同样属于当前人格：Sender 为空会被前端当成默认人格月华。
	assistantTextPushHook(fastAckSender(role.Persona), "text", content, audio, true)
	notifyLunarSpeech(role.Persona, content)
}

func (role *DialogueRole) fail(err error) {
	reason := err.Error()
	logger.Error(lunarCoreModule, "["+Dialogue.Role+"] 请求处理错误: %s", reason)
	stateMu.Lock()
	lastFailure = reason
	stateMu.Unlock()
	reportAgentFailure(reason)
}

// formatHistoricalMessages 格式化历史消息
func (role *DialogueRole) formatHistoricalMessages() {
	if len(role.Messages) == 0 {
		return
	}
	last := messageForPersona(role.Messages[len(role.Messages)-1], role.Persona)
	if last.Role == RoleUser || last.Role == RoleTool {
		return
	}
	role.writeContext(PostMessage{Role: RoleUser, Content: "继续"})
}

// analyzeModelResponse 处理模型响应
func analyzeModelResponse(body ModelResponseBody, cache *ChatCache) {
	if len(body.Choices) == 0 {
		return
	}
	message := body.Choices[0].Message
	if message.Content != "" {
		cache.DescriptionContent = message.Content
	}
	for _, call := range message.ToolCalls {
		raw := strings.TrimSpace(call.Function.Arguments)
		if raw != "" && raw != "{}" {
			var parsed map[string]any
			if json.Unmarshal([]byte(raw), &parsed) != nil {
				logger.Warn(lunarCoreModule, "["+Dialogue.Role+"] 工具调用参数解析失败，已跳过: %s", call.Function.Name)
				continue
			}
		}
		cache.ToolCalls = append(cache.ToolCalls, call)
	}
}

// historyReply 把一段人格输出整理成历史记录：先清洗正文，再补说话人前缀。
//
// 前缀在写入前就拼好，历史里每条人格发言都自带 `[用户: 名字]: `；
// 装配提示词时不剥离或补写（见 model.go 的 dialogMessage），
// 因此谁说的在记录里本来就是明确的，重启后从缓存重放也不丢说话人。
func historyReply(persona, text string) PostMessage {
	body := displayAnswerText(personaReplyBody(persona, text))
	if body != "" {
		body = personaReplyBody(persona, body)
	}
	if body == "" {
		return PostMessage{Role: RoleAssistant, Speaker: personaSpeaker(persona)}
	}
	return PostMessage{
		Role:    RoleAssistant,
		Speaker: personaSpeaker(persona),
		Content: memory.WithSpeakerPrefix(personaSpeaker(persona), body),
	}
}

// contextOnlyMessage 标记只服务于模型上下文的记录：可进入纯追加历史，
// 但不进入持久化缓存与记忆归档。
func contextOnlyMessage(message PostMessage) PostMessage {
	message.ContextOnly = true
	return message
}

// appendOnlyReply 纯追加模型的已生成段：正文、思考与工具调用原样保留。
//
// 不改写角色、不加说话人前缀、不剥思考——下一轮模板会按 reasoning_content
// 重建同一段 token，提示词才能是上一轮序列的严格延长。
// Speaker 只是记忆归属元数据，不进提示词，用来补上无前缀发言的归属。
func appendOnlyReply(persona string, message AssistantMessage) PostMessage {
	return PostMessage{
		Role:             RoleAssistant,
		Speaker:          personaSpeaker(persona),
		Content:          message.Content,
		ReasoningContent: message.Reasoning,
		ToolCalls:        append([]ToolCallItem(nil), message.ToolCalls...),
	}
}

func (role *DialogueRole) replyMessage(message AssistantMessage) PostMessage {
	if role.AppendOnly {
		return appendOnlyReply(role.Persona, message)
	}
	return messageFromAssistant(role.Persona, message)
}

// messageFromAssistant 把助手消息转成历史记录（清洗 + 前缀 + 工具调用）。
//
// 思考区先剥掉再入历史：历史会进上下文、进记忆库、进前端的聊天记录，
// 这三处都不允许出现思考内容。
func messageFromAssistant(persona string, message AssistantMessage) PostMessage {
	_, body := extractThinkingBlocks(message.Content)
	result := historyReply(persona, body)
	if len(message.ToolCalls) > 0 {
		result.ToolCalls = message.ToolCalls
	}
	return result
}
