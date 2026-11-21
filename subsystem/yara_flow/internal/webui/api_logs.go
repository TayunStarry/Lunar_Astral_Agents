package webui

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/storage"
)

// ── 日志流管理 ──

var (
	logSubscribers   []chan string
	logSubscribersMu sync.Mutex
	logBuffer        []string
	logBufferMu      sync.Mutex
	maxLogBuffer     = 500
)

// PushLog 向所有订阅者推送日志行
func PushLog(line string) {
	logBufferMu.Lock()
	logBuffer = append(logBuffer, line)
	if len(logBuffer) > maxLogBuffer {
		logBuffer = logBuffer[len(logBuffer)-maxLogBuffer:]
	}
	logBufferMu.Unlock()

	logSubscribersMu.Lock()
	defer logSubscribersMu.Unlock()
	for _, ch := range logSubscribers {
		select {
		case ch <- line:
		default:
			// 订阅者处理不过来，丢弃
		}
	}
}

// GetRecentLogs 获取最近 N 条日志
func GetRecentLogs(n int) []string {
	logBufferMu.Lock()
	defer logBufferMu.Unlock()
	if len(logBuffer) <= n {
		result := make([]string, len(logBuffer))
		copy(result, logBuffer)
		return result
	}
	start := len(logBuffer) - n
	result := make([]string, n)
	copy(result, logBuffer[start:])
	return result
}

// SubscribeLogs 订阅日志流
func SubscribeLogs() chan string {
	ch := make(chan string, 100)
	logSubscribersMu.Lock()
	logSubscribers = append(logSubscribers, ch)
	logSubscribersMu.Unlock()
	return ch
}

// UnsubscribeLogs 取消订阅
func UnsubscribeLogs(ch chan string) {
	logSubscribersMu.Lock()
	defer logSubscribersMu.Unlock()
	for i, sub := range logSubscribers {
		if sub == ch {
			logSubscribers = append(logSubscribers[:i], logSubscribers[i+1:]...)
			close(ch)
			return
		}
	}
}

// handleChatRecent 最近聊天消息
func (s *Server) handleChatRecent(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := fmt.Sscanf(l, "%d", &limit); err != nil || parsed == 0 {
			limit = 50
		}
	}

	records, err := storage.GetRecentMessages("", "", limit)
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("获取消息失败: %v", err))
		return
	}

	list := make([]map[string]any, 0, len(records))
	for _, r := range records {
		// 计算已读状态：消息时间戳在会话 LastReplyTime 之前即为已读
		isRead := true
		sid := chat.CalculateSessionIDWithInfo(&chat.SessionInfo{
			Platform:  r.Platform,
			UserID:    r.SenderID,
			GroupID:   r.GroupID,
			AccountID: "",
			Scope:     "",
		})
		if sess, ok := chat.DefaultChatManager.GetSession(sid); ok {
			isRead = r.Timestamp <= sess.LastReplyTime
		}

		list = append(list, map[string]any{
			"id":              r.MessageID,
			"platform":        r.Platform,
			"sender_id":       r.SenderID,
			"sender":          r.SenderName,
			"group_id":        r.GroupID,
			"group_name":      r.GroupName,
			"content":         r.Content,
			"direction":       r.Direction,
			"is_at_me":        r.IsAtMe,
			"has_image":       r.HasImage,
			"is_read":         isRead,
			"reply_to_msg_id": r.ReplyToMsgID,
			"timestamp":       r.Timestamp,
		})
	}

	jsonResponse(w, map[string]any{
		"success":  true,
		"messages": list,
		"count":    len(list),
	})
}

// handleLogStream SSE 日志推送
func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		jsonError(w, 500, "不支持 SSE")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// 先发一条 SSE 注释触发首次写入，然后解除 WriteTimeout 限制
	// 否则 http.Server.WriteTimeout(30s) 会周期性断开 SSE 长连接，
	// 浏览器 EventSource 自动重连后又推送缓存日志，导致前端反复弹出旧消息
	fmt.Fprintf(w, ": ok\n\n")
	flusher.Flush()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	// 不再重放历史缓存日志：SSE 重连（EventSource 自动重连/前端指数退避重连）时
	// 若重放 GetRecentLogs(100)，同一条日志会被前端显示多次（实际任务只执行一次）。
	// 日志流只推送连接建立之后的增量日志。

	// 持续监听新日志
	logChan := SubscribeLogs()
	defer UnsubscribeLogs(logChan)

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case logLine, ok := <-logChan:
			if !ok {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", logLine)
			flusher.Flush()
		case <-ticker.C:
			// 心跳
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
