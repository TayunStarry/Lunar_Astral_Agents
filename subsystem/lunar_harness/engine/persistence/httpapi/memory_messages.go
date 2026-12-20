package httpapi

// memory_messages.go 表情包检索端点（前端图片选择器使用）。

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// handleMemoryQueryMessages GET /memory/messages — 表情包检索。
func handleMemoryQueryMessages(w http.ResponseWriter, r *http.Request) {
	if !ensureMemoryReady(w) {
		return
	}
	queryText := strings.TrimSpace(r.URL.Query().Get("query"))
	if queryText == "" {
		writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 查询文本不能为空")
		return
	}
	mediaType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	if mediaType == "" {
		mediaType = "image"
	}
	if mediaType != "image" {
		writeSuccess(w, memoryQueryData{Query: queryText, Type: mediaType})
		return
	}
	topK := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("top_k")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 && value <= 100 {
			topK = value
		}
	}
	entries, err := memory.SearchEmoji(context.Background(), queryText, topK)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("记忆库请求[ERROR] -> 查询失败: %v", err))
		return
	}
	results := make([]memoryMessageData, 0, len(entries))
	for _, entry := range entries {
		results = append(results, memoryMessageData{
			ID:         entry.ID,
			Type:       "image",
			Content:    entry.Content,
			URL:        entry.URL,
			Collection: memory.EmojiPartition,
			Similarity: entry.Similarity,
			Timestamp:  entry.Timestamp,
		})
	}
	writeSuccess(w, memoryQueryData{
		Query:      queryText,
		Type:       mediaType,
		TopK:       topK,
		Results:    results,
		TotalFound: len(results),
	})
}
