package persona

// memorizer.go 窗口轮转的取料阶段。
//
// 只做两件事：把被挤出近期窗口的消息拆成「可入库条目」与「图片候选句柄」。
// 价值过滤、摘要、标准化与落库都在异步轮转管线里完成，本文件不发起任何模型调用，
// 也不阻塞人格回合。

import (
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/resource"
)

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

// rotationItemsFromMessages 把一批被挤出窗口的消息拆成轮转条目与图片句柄。
//
// 跳过工具消息、愿望到期提醒与没有正文的消息；归属与角色复用聊天入库的判定，
// 正文统一走 memory.CleanChatBody 剥离前缀与 @ 标记。
func rotationItemsFromMessages(messages []PostMessage) ([]rotationItem, []string) {
	items := make([]rotationItem, 0, len(messages))
	handles := make([]string, 0, len(messages))
	seenHandle := make(map[string]bool)
	for _, message := range messages {
		if message.Role == RoleTool || message.ContextOnly {
			continue
		}
		content := strings.TrimSpace(memoryRecordText(message))
		if content == "" || isDueWishNotice(content) {
			continue
		}
		record, ok := chatRecordFor(message, content)
		if !ok {
			continue
		}
		body := memory.CleanChatBody(record.Content)
		if body == "" {
			continue
		}
		items = append(items, rotationItem{
			Namespace: record.Speaker,
			Role:      record.Role,
			Content:   body,
			Timestamp: record.Timestamp,
		})
		for _, handle := range messageImageHandles(message) {
			if seenHandle[handle] {
				continue
			}
			seenHandle[handle] = true
			handles = append(handles, handle)
		}
	}
	return items, handles
}

// messageImageHandles 取一条消息里已登记句柄的图片。
func messageImageHandles(message PostMessage) []string {
	out := make([]string, 0)
	for _, item := range asItems(message.Content) {
		if item.Type != ContentImageURL {
			continue
		}
		if handle := strings.TrimSpace(item.ResourceHandle); handle != "" {
			out = append(out, handle)
		}
	}
	return out
}

// registerRotationEmoji 把轮转消息里的图片登记为表情包候选。
//
// 只登记、不判定：本体复制到表情包目录，视觉解读、向量化与入库判定由后续流程完成。
// 登记失败只记日志，不影响记忆落库。
func registerRotationEmoji(handles []string) {
	for _, handle := range handles {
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
