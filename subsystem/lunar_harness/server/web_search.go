package server

// web_search.go 宿主联网搜索 HTTP 入口。
//
// 复用 Search 智能体的「规划 → 抓取 → 摘要」完整链路，供独立应用（如星月艺术工坊的
// 演出视频任务体系）在企划阶段补充话题资料。搜索耗时长，处理器自行使用独立超时。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/Search"
)

type webSearchRequest struct {
	Query string `json:"query"`
}

// WebSearchHandler 执行一次联网搜索并返回摘要报告。
// POST /web-search/  body: {"query":"..."}
func WebSearchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只支持 POST"})
		return
	}
	var req webSearchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体不是有效 JSON"})
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "搜索主题不能为空"})
		return
	}
	started := time.Now()
	report, err := Search.Run(query)
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "error": "联网搜索失败：" + err.Error(), "elapsedMs": elapsed,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"query":     query,
		"report":    report,
		"elapsedMs": elapsed,
	})
}
