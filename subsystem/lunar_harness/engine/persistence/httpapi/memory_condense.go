package httpapi

// memory_condense.go 超长记忆正文精简端点。

import (
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// memoryCondenseRequest 精简请求：正文与字符上限。
type memoryCondenseRequest struct {
	Text  string `json:"text"`
	Limit int    `json:"limit"`
}

// memoryCondenseData 精简结果与最终字符数。
type memoryCondenseData struct {
	Text  string `json:"text"`
	Chars int    `json:"chars"`
	Limit int    `json:"limit"`
}

// handleMemoryCondense POST /memory/condense — 把超长记忆正文精简到上限内。
//
// 前端只提交原文与上限，提示词、模型调用与长度校验都在后端完成；
// 精简结果即使仍超限也原样返回，由前端提示用户手动处理，绝不截断文本。
func handleMemoryCondense(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "记忆库请求[ERROR] -> 仅支持 POST")
		return
	}
	var req memoryCondenseRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 待精简的文本不能为空")
		return
	}
	limit := req.Limit
	if limit <= 0 || limit > memory.MaxManagedContentRunes {
		limit = memory.MaxManagedContentRunes
	}
	if count := len([]rune(text)); count <= limit {
		writeSuccess(w, memoryCondenseData{Text: text, Chars: count, Limit: limit})
		return
	}
	if CondenseMemoryFunc == nil {
		writeError(w, http.StatusServiceUnavailable, "记忆库请求[ERROR] -> 精简能力未装配")
		return
	}
	condensed, err := CondenseMemoryFunc(r.Context(), text, limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, "记忆库请求[ERROR] -> 精简失败: "+err.Error())
		return
	}
	condensed = strings.TrimSpace(condensed)
	if condensed == "" {
		writeError(w, http.StatusBadGateway, "记忆库请求[ERROR] -> 精简结果为空")
		return
	}
	writeSuccess(w, memoryCondenseData{Text: condensed, Chars: len([]rune(condensed)), Limit: limit})
}
