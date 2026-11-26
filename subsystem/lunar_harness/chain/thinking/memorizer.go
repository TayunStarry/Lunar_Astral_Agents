package thinking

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
)

// persistUnreadRecords 把缓冲消息逐个写入记忆库
//
// 进入这里的消息已经越过月华的 48 条对话窗口（ContextLimit），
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
		if persistMemory(content) {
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
		if handle == "" && item.ImageURL != nil {
			handle = handleFromVisionURL(item.ImageURL.URL)
		}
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
// 图片句柄优先取清洗阶段记下的句柄，其次从视觉读取地址的 tag 参数解析；
// 两者都没有时写入明确的缺失说明，避免图片被静默丢弃。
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
			if handle == "" && item.ImageURL != nil {
				handle = handleFromVisionURL(item.ImageURL.URL)
			}
			if handle == "" {
				handle = missingImageHandleText
			}
			parts = append(parts, handle)
		}
	}
	return strings.Join(parts, " ")
}

// queryRagTemplate 检索并按模板渲染长期记忆。
func (role *MemorizerRole) queryRagTemplate(userMessages []string) string {
	attitudes := ragAttitudeSentences(userMessages)
	if !ensureMemoryReady() {
		logger.Warn(lunarCoreModule, "[记忆] 记忆库未就绪，只保留态度与近期记忆标题")
		return renderRagTemplate(memory.CompletionResult{}, attitudes)
	}
	guide := strings.Join(userMessages, "\n")
	result, err := memory.AutomaticContextCompletion(context.Background(), guide, memory.TopKDefault)
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆] 上下文补全失败，只保留态度与近期记忆标题: %v", err)
		return renderRagTemplate(memory.CompletionResult{}, attitudes)
	}
	return renderRagTemplate(result, attitudes)
}

// ragAttitudeSentences 按用户名取态度评价（确定性映射，不调模型）。
//
// 只从当前会话消息的前缀里取用户名；没有态度数据时该用户不产生键，渲染时整行省略。
// 琉璃是人格而不是用户，即便历史数据里残留过她的态度分，也不渲染成「对用户的态度」。
func ragAttitudeSentences(userMessages []string) map[string]string {
	attitudes := make(map[string]string)
	for _, message := range userMessages {
		parts := memory.SplitConversationPrefix(strings.TrimSpace(message))
		userName := strings.TrimSpace(parts.UserName)
		if userName == "" || userName == Crystal.SpeakerName {
			continue
		}
		if _, seen := attitudes[userName]; seen {
			continue
		}
		if text := wishchain.AttitudeSentence(userName); text != "" {
			attitudes[userName] = text
		}
	}
	if len(attitudes) == 0 {
		return nil
	}
	return attitudes
}
