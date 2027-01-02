package persona

// life_diary.go 生活事件完成后的日记生成。
//
// 事件完成后由生活链随机指定一位人格，把真实账本整理的「事件记录」
// 作为临时运行时消息传给该人格；消息只在本次生成中可见，不进入上下文历史、
// 不写入持久化缓存。日记只依据真实发生的操作、结果与数值变化来写。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// splitLifeDiaryMessages 把日记任务从本批消息中拆出，其余消息保持原顺序。
func splitLifeDiaryMessages(messages []PostMessage) (diaries []PostMessage, rest []PostMessage) {
	for _, message := range messages {
		if message.Source == lifeDiarySource {
			diaries = append(diaries, message)
			continue
		}
		rest = append(rest, message)
	}
	return diaries, rest
}

// runLifeDiaryTurn 用临时运行时消息让对应人格写一篇日记。
//
// 事件记录只作为临时运行时消息参与本次生成，不进入上下文历史；
// 日记正文写入双人格共享的日记记忆分组，不推送为聊天消息。
func runLifeDiaryTurn(message PostMessage) {
	persona := normalizePersona(message.Persona)
	record := strings.TrimSpace(messageText(message))
	if record == "" {
		logger.Warn(lunarCoreModule, "[日记] 事件记录为空，跳过本次日记生成")
		return
	}

	turnPersonaValue.Store(persona)
	defer turnPersonaValue.Store("")
	agentstatus.Push(agentstatus.Diary)
	defer agentstatus.Clear(agentstatus.Diary)

	dialogueRole.applyPersona(personaConfig(persona))
	dialogueRole.clearLifeDecision()
	// 编写日记前先触发上下文压缩与整理（清工具回执、压缩超长消息、必要时提前轮转）。
	dialogueRole.prepareContext(nil)

	temporary := []PostMessage{{
		Role:        RoleUser,
		Source:      lifeDiarySource,
		ContextOnly: true,
		Content:     lifeDiaryTaskText(persona, record),
	}}
	text, err := dialogueRole.generateTemporary(temporary)
	if err != nil {
		logger.Warn(lunarCoreModule, "[日记] %s 日记生成失败: %v", personaSpeaker(persona), err)
		return
	}
	_, body := extractThinkingBlocks(text)
	body = personaReplyBody(persona, body)
	if body == "" {
		logger.Warn(lunarCoreModule, "[日记] %s 日记正文为空", personaSpeaker(persona))
		return
	}
	if !ensureMemoryReady() {
		logger.Warn(lunarCoreModule, "[日记] 记忆库未就绪，本次日记未写入")
		return
	}
	entry := memory.ChatRecord{
		Speaker:   memory.GroupDiary,
		Role:      memory.RoleAssistant,
		Content:   memory.WithSpeakerPrefix(personaSpeaker(persona), body),
		Timestamp: time.Now().Unix(),
	}
	if _, err := memory.StoreChatRecord(context.Background(), entry); err != nil {
		logger.Warn(lunarCoreModule, "[日记] 写入记忆库失败: %v", err)
		return
	}
	logger.Info(lunarCoreModule, "[日记] %s 已完成生活事件日记（%d 字）", personaSpeaker(persona), len([]rune(body)))
}

// lifeDiaryTaskText 日记任务的临时运行时消息。
func lifeDiaryTaskText(persona, record string) string {
	var builder strings.Builder
	builder.WriteString("## 写日记\n")
	builder.WriteString("（这是临时任务，不是对方刚说的话，也不要当成对话回复；请用你自己平时的口吻，把今天经历的这件事写成一篇完整日记。这是写日记，不是日常短回复。）\n")
	builder.WriteString("- 日期：")
	builder.WriteString(time.Now().Format("2006-01-02"))
	builder.WriteString("\n- 事件记录（来自真实账本，只包含实际发生的操作、结果与数值变化）：\n")
	builder.WriteString(record)
	builder.WriteString("\n\n要求：本次写日记不受日常回复「最多 1 句 / 约 20 字」的限制，")
	builder.WriteString("请以")
	builder.WriteString(personaSpeaker(persona))
	builder.WriteString("自己的语言风格与视角写完整的一篇日记（建议 300-800 字），写清这件事的开始、经过、结尾、地点、人物、收获、付出，以及当时的情绪变化与心情起伏；只写记录里真实发生的事，不要编造没有发生的经过；只输出日记正文，不要用列表。")
	return builder.String()
}
