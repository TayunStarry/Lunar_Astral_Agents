package persona

// life_event_bubble.go 生活事件场景气泡：前端居中虚线气泡 + 共享历史上下文。
//
// 气泡以 event 角色写入对话缓存并推送给前端；同时作为无发送者前缀的上下文消息
// 进入共享历史，参与正常的上下文压缩。轮转入库时因为没有用户名，会被空分区过滤遗弃。

import (
	"strings"
	"time"
)

// ensureLifeEventBubble 确保场景气泡已展示并写入缓存；若近期缓存已有同一场景气泡则复用，返回 (id, 是否新建)。
func ensureLifeEventBubble(bubble string) (string, bool) {
	content := strings.TrimSpace(bubble)
	if content == "" {
		return "", false
	}
	cacheMu.Lock()
	for i := len(cachedMessages) - 1; i >= 0; i-- {
		record := cachedMessages[i]
		if record.Role == RoleEvent && record.Content == content {
			id := record.ID
			cacheMu.Unlock()
			return id, false
		}
	}
	cacheMu.Unlock()
	record := CachedMessage{
		ID:         newID(),
		Role:       RoleEvent,
		Categories: []string{"life_event"},
		Content:    content,
		Timestamp:  time.Now().UnixMilli(),
	}
	PushMessageFunc("context", PushContextData{
		ID:      record.ID,
		Type:    "life_event",
		Content: content,
	})
	appendCachedMessage(record)
	persistConversation()
	return record.ID, true
}

// pushLifeEventBubble 把当前生活事件步骤的场景上下文推送到前端并写入对话缓存，返回稳定消息 ID。
func pushLifeEventBubble(bubble string) string {
	id, _ := ensureLifeEventBubble(bubble)
	return id
}
