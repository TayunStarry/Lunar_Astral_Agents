package persona

import (
	"context"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// persistUnreadRecords 把缓冲消息逐个写入记忆库
//
// 进入这里的是被近期记忆窗口批量淘汰（触顶后移出最早一半）的消息，
// 属于远期记忆：只保留文本与资源句柄，图片本体、播放地址与二进制一律不入库。
func (role *MemorizerRole) persistUnreadRecords() {
	unreadMu.Lock()
	records := append([]PostMessage(nil), unreadRecords...)
	unreadMu.Unlock()
	if len(records) == 0 {
		return
	}
	if !ensureMemoryReady() {
		logger.Warn(lunarCoreModule, "[记忆] 记忆库未就绪，保留缓冲消息待下次触发")
		return
	}
	written := 0
	for _, message := range records {
		if message.Role == RoleTool {
			continue
		}
		content := strings.TrimSpace(memoryRecordText(message))
		// 愿望提醒是生活体系生成的内部消息（以琉璃名义的「XX愿望到期」），
		// 不属于任何人的真实发言，一律不进远期记忆，避免污染分区与整理结果
		if isDueWishNotice(content) {
			continue
		}
		if persistMemory(message, content) {
			written++
		}
		// 被顶出近期窗口的图片同时登记为表情包候选：本体复制到表情包目录，
		// 是否入库交给生活链「模因剪裁」阶段判定。
		registerEmojiCandidates(message)
	}
	unreadMu.Lock()
	unreadRecords = nil
	unreadMu.Unlock()
	logger.Info(lunarCoreModule, "[记忆] 已写入 %d 条消息到记忆库", written)
}

// registerEmojiCandidates 把一条消息里的图片登记为表情包候选。
//
// 只登记、不判定：视觉解读、向量化与入库判定都在生活链「模因剪裁」阶段完成。
func registerEmojiCandidates(message PostMessage) {
	items := asItems(message.Content)
	for _, item := range items {
		if item.Type != ContentImageURL {
			continue
		}
		handle := strings.TrimSpace(item.ResourceHandle)
		if handle == "" {
			continue
		}
		res, ok := resource.Lookup(handle)
		if !ok || res.Kind != resource.KindImage {
			continue
		}
		blobRel := strings.TrimSpace(res.BlobPath)
		if blobRel == "" {
			continue
		}
		abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(blobRel))
		if _, err := memory.AddChatImageCandidate(abs, res.Handle, "chat-image"); err != nil {
			logger.Warn(lunarCoreModule, "[记忆] 登记表情包候选失败: %v", err)
		}
	}
}

// memoryRecordText 远期记忆的文本形态：只保留文本与资源句柄。
//
// 图片句柄取清洗阶段记下的资源句柄；缺失时写入明确的缺失说明，
// 避免图片被静默丢弃。
func memoryRecordText(message PostMessage) string {
	if text, ok := message.Content.(string); ok {
		return text
	}
	items := asItems(message.Content)
	if len(items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case ContentText:
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			}
		case ContentImageURL:
			handle := strings.TrimSpace(item.ResourceHandle)
			if handle == "" {
				handle = missingImageHandleText
			}
			parts = append(parts, handle)
		}
	}
	return strings.Join(parts, " ")
}

// buildRagMessages 按本轮应答人格与用户消息召回三段记忆，转成模型上下文消息。
//
// 发言者与全局两段是用户侧上下文；应答者自己的发言逐条还原成 assistant，
// 角色始终是助理，只靠正文里的用户前缀区分是谁。
func (role *MemorizerRole) buildRagMessages(persona string, userMessages []string) []PostMessage {
	speaker, query := lastSpeakerAndQuery(userMessages)
	attitude := ragAttitudeSentence(speaker)
	if !ensureMemoryReady() {
		logger.Warn(lunarCoreModule, "[记忆] 记忆库未就绪，本轮只带态度评价")
		if text := renderSpeakerRag(speaker, attitude, nil); text != "" {
			return []PostMessage{{Role: RoleUser, Content: text}}
		}
		return nil
	}
	if query == "" {
		if text := renderSpeakerRag(speaker, attitude, nil); text != "" {
			return []PostMessage{{Role: RoleUser, Content: text}}
		}
		return nil
	}
	result, err := memory.Recall(context.Background(), memory.RecallRequest{
		Speaker: speaker,
		Persona: personaSpeaker(persona),
		Query:   query,
	})
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆] 三段召回失败，本轮只带态度评价: %v", err)
		if text := renderSpeakerRag(speaker, attitude, nil); text != "" {
			return []PostMessage{{Role: RoleUser, Content: text}}
		}
		return nil
	}

	messages := make([]PostMessage, 0, len(result.Persona)+2)
	if text := renderSpeakerRag(speaker, attitude, result.Speaker); text != "" {
		messages = append(messages, PostMessage{Role: RoleUser, Content: text})
	}
	for _, entry := range result.Persona {
		body := strings.TrimSpace(entry.Content)
		if body == "" {
			continue
		}
		messages = append(messages, PostMessage{
			Role:    RoleAssistant,
			Content: memory.WithSpeakerPrefix(personaSpeaker(persona), body),
		})
	}
	if text := renderGlobalRag(result.Global); text != "" {
		messages = append(messages, PostMessage{Role: RoleUser, Content: text})
	}
	return messages
}

// lastSpeakerAndQuery 取本轮最后一个用户发言者与合并后的查询正文。
//
// 月华 / 琉璃的前缀是人格自己的发言（含系统代发与愿望提醒），不算用户发言者。
func lastSpeakerAndQuery(userMessages []string) (string, string) {
	speaker := ""
	bodies := make([]string, 0, len(userMessages))
	for _, message := range userMessages {
		parts := memory.SplitConversationPrefix(strings.TrimSpace(message))
		name := strings.TrimSpace(parts.UserName)
		if name == agentinfo.SpeakerLunar || name == agentinfo.SpeakerCrystal {
			continue
		}
		if name != "" {
			speaker = name
		}
		if body := strings.TrimSpace(parts.Body); body != "" {
			bodies = append(bodies, body)
		}
	}
	return speaker, strings.Join(bodies, " ")
}

// ragAttitudeSentence 取发言者的态度评价（确定性映射，不调模型）。
//
// 没有态度数据时返回空串，渲染时整行省略；琉璃是人格而不是用户，不渲染成「对用户的态度」。
func ragAttitudeSentence(speaker string) string {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" || speaker == Crystal.SpeakerName {
		return ""
	}
	return wishchain.AttitudeSentence(speaker)
}
