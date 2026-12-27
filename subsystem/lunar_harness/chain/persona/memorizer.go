package persona

// memorizer.go 窗口轮转的取料阶段。
//
// 只做一件事：把被挤出近期窗口的消息拆成可入库条目。
// 价值过滤、摘要、标准化与落库都在异步轮转管线里完成，本文件不发起任何模型调用，
// 也不阻塞人格回合。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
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

// rotationItemsFromMessages 把一批被挤出窗口的消息拆成轮转条目。
//
// 跳过工具消息、运行时消息与没有正文的消息；归属与角色复用聊天入库的判定，
// 正文统一走 memory.CleanChatBody 剥离前缀与 @ 标记。
func rotationItemsFromMessages(messages []PostMessage) []rotationItem {
	items := make([]rotationItem, 0, len(messages))
	for _, message := range messages {
		if message.Role == RoleTool || message.ContextOnly {
			continue
		}
		content := strings.TrimSpace(memoryRecordText(message))
		if content == "" {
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
	}
	return items
}
