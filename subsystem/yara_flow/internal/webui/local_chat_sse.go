package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
)

const localChatEventBufferSize = 200

// localChatEventHub 本地聊天事件总线：发布、缓存、订阅与重连补发。
type localChatEventHub struct {
	mu        sync.Mutex
	seq       int64
	buffer    []LocalChatEvent
	subs      map[chan LocalChatEvent]struct{}
	lastReply LocalChatEvent
	// droppedCritical 关键帧（reply/turn_completed）因订阅者缓冲满被丢弃的累计数。
	droppedCritical int64
}

var localChatHub = &localChatEventHub{
	subs: make(map[chan LocalChatEvent]struct{}),
}

// PublishLocalChatEvent 推送一条本地聊天事件并缓存，供 SSE 客户端与重连使用。
func PublishLocalChatEvent(event LocalChatEvent) {
	if event.CreatedAt == 0 {
		event.CreatedAt = time.Now().UnixMilli()
	}

	localChatHub.mu.Lock()
	localChatHub.seq++
	event.ID = localChatHub.seq
	localChatHub.buffer = append(localChatHub.buffer, event)
	if len(localChatHub.buffer) > localChatEventBufferSize {
		localChatHub.buffer = localChatHub.buffer[len(localChatHub.buffer)-localChatEventBufferSize:]
	}
	if event.Type == "reply" && strings.TrimSpace(event.Reply) != "" {
		localChatHub.lastReply = event
	}
	criticalDropped := false
	droppedTotal := localChatHub.droppedCritical
	for ch := range localChatHub.subs {
		select {
		case ch <- event:
		default:
			// 关键帧丢弃会让前端收不到回复/回合结束，必须留痕；普通增量帧仍静默丢弃。
			if event.Type == "reply" || event.Type == "turn_completed" {
				localChatHub.droppedCritical++
				criticalDropped = true
				droppedTotal = localChatHub.droppedCritical
			}
		}
	}
	localChatHub.mu.Unlock()

	if criticalDropped {
		logger.Sugar.Warnw("[本地聊天] SSE 关键事件入队失败已丢弃",
			"session_id", event.SessionID, "event_type", event.Type,
			"event_id", event.ID, "dropped_total", droppedTotal)
	}
}

// SubscribeLocalChatEvents 订阅事件流；返回取消函数。
func SubscribeLocalChatEvents() (chan LocalChatEvent, func()) {
	ch := make(chan LocalChatEvent, 64)
	localChatHub.mu.Lock()
	localChatHub.subs[ch] = struct{}{}
	localChatHub.mu.Unlock()

	cancel := func() {
		localChatHub.mu.Lock()
		if _, ok := localChatHub.subs[ch]; ok {
			delete(localChatHub.subs, ch)
			close(ch)
		}
		localChatHub.mu.Unlock()
	}
	return ch, cancel
}

// RecentLocalChatEvents 返回缓冲区内的事件副本。
func RecentLocalChatEvents() []LocalChatEvent {
	localChatHub.mu.Lock()
	defer localChatHub.mu.Unlock()
	events := make([]LocalChatEvent, len(localChatHub.buffer))
	copy(events, localChatHub.buffer)
	return events
}

// LastLocalChatReply 返回最近一条助手回复事件。
func LastLocalChatReply() (LocalChatEvent, bool) {
	localChatHub.mu.Lock()
	defer localChatHub.mu.Unlock()
	if localChatHub.lastReply.ID == 0 {
		return LocalChatEvent{}, false
	}
	return localChatHub.lastReply, true
}

// handleLocalChatEvents GET /api/local-chat/events：SSE 推送状态、等待、回复与取消。
func (s *Server) handleLocalChatEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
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

	fmt.Fprint(w, ": ok\n\n")
	flusher.Flush()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	ch, cancel := SubscribeLocalChatEvents()
	defer cancel()

	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if status, err := s.localChatProvider.LocalChatStatus(r.Context(), sessionID); err == nil {
		writeLocalChatEvent(w, flusher, LocalChatEvent{
			Type:          "status",
			SessionID:     sessionID,
			State:         status.State,
			TurnID:        status.TurnID,
			WaitReason:    status.WaitReason,
			WaitRemaining: status.WaitRemaining,
			WaitUntil:     status.WaitUntil,
		})
	}

	// 重连补发：有 Last-Event-ID 时按序号补发缺失事件（保持原 id 语义，前端按 id 去重）；
	// 首连（无 Last-Event-ID）时补最近一条助手回复，避免刷新后错过刚落地的回复。
	sentID := int64(0)
	lastEventID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastEventID == "" {
		lastEventID = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	if lastEventID != "" {
		if parsed, err := strconv.ParseInt(lastEventID, 10, 64); err == nil {
			sentID = parsed
			for _, event := range RecentLocalChatEvents() {
				if event.ID > sentID {
					event.Replayed = true
					writeLocalChatEvent(w, flusher, event)
					sentID = event.ID
				}
			}
		}
	} else if last, ok := LastLocalChatReply(); ok {
		// 补发沿用原始事件 ID，sentID 随之推进，后续实时事件不会重复。
		last.Replayed = true
		writeLocalChatEvent(w, flusher, last)
		sentID = last.ID
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		case event, ok := <-ch:
			if !ok {
				return
			}
			if event.ID > 0 && event.ID <= sentID {
				continue
			}
			if event.ID > sentID {
				sentID = event.ID
			}
			writeLocalChatEvent(w, flusher, event)
		}
	}
}

func writeLocalChatEvent(w http.ResponseWriter, flusher http.Flusher, event LocalChatEvent) {
	if event.CreatedAt == 0 {
		event.CreatedAt = time.Now().UnixMilli()
	}
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	if event.ID > 0 {
		fmt.Fprintf(w, "id: %d\n", event.ID)
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}
