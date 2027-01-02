package httpapi

// history.go 聊天历史双向游标拉取。
//
// GET /chat/history?since=<unix_ms>&before=<unix_ms>&limit=<条数>
//
// since 为客户端本地最新一条消息的时间戳；只返回不早于它的记录，
// 客户端按 ID 去重即可，不会因为同毫秒消息而漏拉。since 省略或为 0 时
// 返回最新 limit 条。
//
// before 为向上翻页游标（客户端已加载的最早一条消息的时间戳）；只返回
// 严格早于它的记录，并取这批结果里最靠后的 limit 条，供客户端逐页向前补。
// 两个游标互斥，before 优先：翻页请求不会同时带上 since。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
)

// chatHistoryFile 统一聊天记录文件（相对 LocalDir）。
var chatHistoryFile = database.RelFor("messages.json")

// chatHistoryResponse 增量历史响应：messages 为原始记录，latest 为服务端当前最新时间戳
type chatHistoryResponse struct {
	Messages []json.RawMessage `json:"messages"`
	Latest   int64             `json:"latest"`
}

// ChatHistoryHandler 输出聊天历史（GET /chat/history?since=&before=&limit=）
func ChatHistoryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 48
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 200 {
		limit = 200
	}
	var since int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			since = parsed
		}
	}
	var before int64
	if raw := r.URL.Query().Get("before"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			before = parsed
		}
	}

	abs := filepath.Join(config.LocalDir, filepath.FromSlash(chatHistoryFile))
	data, err := os.ReadFile(abs)
	if err != nil {
		if os.IsNotExist(err) {
			writeChatHistory(w, nil, 0)
			return
		}
		http.Error(w, "读取聊天记录失败", http.StatusInternalServerError)
		return
	}

	var records []json.RawMessage
	if err := json.Unmarshal(data, &records); err != nil {
		http.Error(w, "聊天记录格式无效", http.StatusInternalServerError)
		return
	}

	filtered := make([]json.RawMessage, 0, len(records))
	var latest int64
	for _, raw := range records {
		var meta struct {
			Timestamp int64 `json:"timestamp"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		if meta.Timestamp > latest {
			latest = meta.Timestamp
		}
		// 向上翻页：只要严格早于 before 的记录
		if before > 0 && meta.Timestamp >= before {
			continue
		}
		// 用 >= 而不是 >：同一毫秒内的多条消息也要带上，客户端按 ID 去重
		if before == 0 && since > 0 && meta.Timestamp < since {
			continue
		}
		filtered = append(filtered, raw)
	}
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	writeChatHistory(w, filtered, latest)
}

// writeChatHistory 输出增量响应；空结果也返回合法 JSON，客户端无需区分 404。
func writeChatHistory(w http.ResponseWriter, messages []json.RawMessage, latest int64) {
	if messages == nil {
		messages = []json.RawMessage{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	_ = json.NewEncoder(w).Encode(chatHistoryResponse{Messages: messages, Latest: latest})
}
