package thinking

// crystal_route.go 明确点名琉璃的对话直接交给琉璃处理。
//
// 统一聊天界面不再区分两个输入入口：用户消息里「@琉璃」时，
// 本轮绕过月华的人格推理，直接由琉璃智能体回应；其余消息仍由月华承担。
// 只认 @ 是为了避免「以琉璃开头」被误判——第三人称叙述或连续对话时，
// 普通文本不该把整轮转给琉璃，更不该因此形成自启动式的重复应答。
// 琉璃的回复复用同一条助手推送链路，但使用琉璃自己的参考音色。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// crystalTurnTimeout 点名琉璃的单轮整体超时
const crystalTurnTimeout = 10 * time.Minute

// crystalAddressedInstruction 判断本轮是否点名琉璃，并返回最后一条用户文本。
// 只检查最后一条用户消息：点名是「对他说」，前面的话题不应把整轮转给琉璃。
func crystalAddressedInstruction(messages []PostMessage) (string, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != RoleUser {
			continue
		}
		text := strings.TrimSpace(messageText(messages[i]))
		return text, crystalAddressed(text)
	}
	return "", false
}

// crystalAddressed 判断文本是否在呼叫琉璃：只认 @琉璃。
func crystalAddressed(text string) bool {
	if text == "" {
		return false
	}
	return strings.Contains(text, "@琉璃")
}

// runCrystalDialogue 让琉璃回应当前回合。
func runCrystalDialogue(instruction string) {
	ctx, cancel := context.WithTimeout(context.Background(), crystalTurnTimeout)
	defer cancel()
	result, err := Crystal.Run(ctx, Crystal.Request{
		Instruction: instruction,
		// 琉璃的 RAG 只查她自己的记忆分区，不混入月华与用户的记忆。
		Memory: crystalMemoryContext(ctx, instruction),
		// 统一聊天记录里最新 48 条：琉璃被点名时带上与用户（含月华）的往来，
		// 不再只给最后一条消息（见 crystal_history.go）
		History: crystalHistoryMessages(maxCacheMessages, instruction),
	})
	if err != nil {
		logger.Warn(lunarCoreModule, "[琉璃] 本轮应答失败: %v", err)
		failure := Crystal.NoticeFailure()
		pushAssistantContextFrom(Crystal.SpeakerName, "text", failure, synthesizeCrystalReply(failure), false)
		return
	}
	text := strings.TrimSpace(result.Summary)
	if text == "" {
		text = Crystal.NoticeFailure()
	}
	pushAssistantContextFrom(Crystal.SpeakerName, "text", text, synthesizeCrystalReply(text), false)
}

// synthesizeCrystalReply 用琉璃自己的参考音色合成回复（没有任何 TTS 消费方时跳过）。
func synthesizeCrystalReply(text string) string {
	if !ttsConsumerOnline() {
		return ""
	}
	audio, err := synthesizeCrystalSpeech(cleanTextForTTS(text))
	if err != nil {
		logger.Warn(lunarCoreModule, "[琉璃] TTS合成失败: %v", err)
		return ""
	}
	return audio
}

// crystalMemoryContext 检索琉璃自己的记忆分区，并渲染成 Markdown 列表。
//
// 只调用单角色查询（分区名就是琉璃的说话人用户名），不碰月华与用户的记忆；
// 记忆库不可用或检索失败时返回空串，本轮按无记忆继续。
func crystalMemoryContext(ctx context.Context, instruction string) string {
	if !ensureMemoryReady() {
		return ""
	}
	entries, err := memory.SingleUserContextMemory(ctx, Crystal.SpeakerName, instruction, 0)
	if err != nil {
		logger.Warn(lunarCoreModule, "[琉璃] 记忆检索失败，按无记忆继续: %v", err)
		return ""
	}
	return strings.Join(ragEntryLines(entries, 0, false), "\n")
}
