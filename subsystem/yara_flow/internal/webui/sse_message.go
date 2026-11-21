package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/download"
)

// MessageStatusEvent 消息处理状态事件
type MessageStatusEvent struct {
	Type         string  `json:"type"`                    // pipeline_start, stage_complete, pipeline_end
	TraceID      string  `json:"trace_id,omitempty"`      // 当前消息的 trace ID
	MsgID        string  `json:"msg_id,omitempty"`        // 消息 ID
	Stage        string  `json:"stage,omitempty"`         // 阶段名称
	DurationMs   int64   `json:"duration_ms,omitempty"`   // 阶段耗时（毫秒）
	TotalMs      float64 `json:"total_ms,omitempty"`      // 总耗时（毫秒）
	StageCount   int     `json:"stage_count,omitempty"`   // 阶段总数
	Content      string  `json:"content,omitempty"`       // 消息内容摘要
	GroupID      string  `json:"group_id,omitempty"`      // 群组
	SenderID     string  `json:"sender_id,omitempty"`     // 发送者
	ShouldReply  bool    `json:"should_reply,omitempty"`  // 是否触发了回复
	ReplyContent string  `json:"reply_content,omitempty"` // 回复内容摘要
	IsRead       bool    `json:"is_read"`                 // 是否已被查看（机器人回复后视为已读）
	CreatedAt    int64   `json:"created_at"`              // 事件时间戳
	Seq          int64   `json:"-"`                       // 事件流序号，仅用于 SSE id: 与重连去重
}

var (
	msgSubscribers   []chan MessageStatusEvent
	msgSubscribersMu sync.Mutex
	msgBuffer        []MessageStatusEvent
	msgBufferMu      sync.Mutex
	msgSeq           int64
	maxMsgBuffer     = 200
)

// PushMessageStatus 推送消息处理状态事件到所有 SSE 客户端
func PushMessageStatus(event MessageStatusEvent) {
	event.CreatedAt = time.Now().UnixMilli()

	// 计算已读状态：消息时间戳在会话 LastReplyTime 之前即为已读
	// 只有 MsgID+SenderID 的本地消息也要计算，但缺少 MsgID 的事件无法定位会话。
	if event.MsgID != "" && (event.GroupID != "" || event.SenderID != "") {
		sid := chat.CalculateSessionIDWithInfo(&chat.SessionInfo{
			Platform: "lunar",
			UserID:   event.SenderID,
			GroupID:  event.GroupID,
		})
		if sess, ok := chat.DefaultChatManager.GetSession(sid); ok {
			event.IsRead = event.CreatedAt <= sess.LastReplyTime
		}
	}

	msgBufferMu.Lock()
	msgSeq++
	event.Seq = msgSeq
	msgBuffer = append(msgBuffer, event)
	if len(msgBuffer) > maxMsgBuffer {
		msgBuffer = msgBuffer[len(msgBuffer)-maxMsgBuffer:]
	}
	msgBufferMu.Unlock()

	msgSubscribersMu.Lock()
	defer msgSubscribersMu.Unlock()
	for _, ch := range msgSubscribers {
		select {
		case ch <- event:
		default:
			// 订阅者处理不过来，丢弃
		}
	}
}

// GetRecentMessageEvents 获取最近 N 条消息事件
func GetRecentMessageEvents(n int) []MessageStatusEvent {
	msgBufferMu.Lock()
	defer msgBufferMu.Unlock()
	if len(msgBuffer) <= n {
		result := make([]MessageStatusEvent, len(msgBuffer))
		copy(result, msgBuffer)
		return result
	}
	start := len(msgBuffer) - n
	result := make([]MessageStatusEvent, n)
	copy(result, msgBuffer[start:])
	return result
}

// SubscribeMessageEvents 订阅消息事件流
func SubscribeMessageEvents() chan MessageStatusEvent {
	ch := make(chan MessageStatusEvent, 100)
	msgSubscribersMu.Lock()
	msgSubscribers = append(msgSubscribers, ch)
	msgSubscribersMu.Unlock()
	return ch
}

// UnsubscribeMessageEvents 取消订阅
func UnsubscribeMessageEvents(ch chan MessageStatusEvent) {
	msgSubscribersMu.Lock()
	defer msgSubscribersMu.Unlock()
	for i, sub := range msgSubscribers {
		if sub == ch {
			msgSubscribers = append(msgSubscribers[:i], msgSubscribers[i+1:]...)
			close(ch)
			return
		}
	}
}

func (s *Server) handleMessageStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		jsonError(w, 500, "SSE not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	// 解除 WriteTimeout 限制，避免 SSE 长连接被周期性断开
	fmt.Fprintf(w, ": ok\n\n")
	flusher.Flush()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	// 有 Last-Event-ID 时按序号补发缺失事件；首连（无 ID）才回放最近 20 条作为初始快照。
	// 这样浏览器重连不会重复收到旧事件，前端也无需按内容猜测去重。
	sentID := int64(0)
	lastEventID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastEventID == "" {
		lastEventID = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if lastEventID != "" {
		if parsed, err := strconv.ParseInt(lastEventID, 10, 64); err == nil {
			sentID = parsed
			for _, event := range GetRecentMessageEvents(maxMsgBuffer) {
				if event.Seq > sentID {
					writeMessageStatusEvent(w, flusher, event)
					sentID = event.Seq
				}
			}
		}
	} else {
		for _, event := range GetRecentMessageEvents(20) {
			writeMessageStatusEvent(w, flusher, event)
			if event.Seq > sentID {
				sentID = event.Seq
			}
		}
	}

	ch := SubscribeMessageEvents()
	defer UnsubscribeMessageEvents(ch)

	// 心跳定时器：每 30 秒发送注释行，防止代理/防火墙断开空闲连接
	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case event, ok := <-ch:
			if !ok {
				return
			}
			if event.Seq > 0 && event.Seq <= sentID {
				continue
			}
			if event.Seq > sentID {
				sentID = event.Seq
			}
			writeMessageStatusEvent(w, flusher, event)
		}
	}
}

// writeMessageStatusEvent 写出单条消息事件；有 Seq 时带 id: 供浏览器 Last-Event-ID 去重。
func writeMessageStatusEvent(w http.ResponseWriter, flusher http.Flusher, event MessageStatusEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	if event.Seq > 0 {
		fmt.Fprintf(w, "id: %d\n", event.Seq)
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// handleDownloadProgressStream 处理下载进度 SSE 连接
func (s *Server) handleDownloadProgressStream(w http.ResponseWriter, r *http.Request) {
	download.HandleProgressSSE(w, r)
}

// handleThunderCheck 检测/重新检测迅雷是否可用
func (s *Server) handleThunderCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// GET: 返回缓存的检测结果
		available := download.IsThunderAvailable()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"available": available,
		})
		return
	}

	if r.Method == http.MethodPost {
		// POST: 重新检测
		available := download.CheckThunderAvailable()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"available": available,
		})
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}
