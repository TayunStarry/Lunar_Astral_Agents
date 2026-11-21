package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"YaraFlow/internal/browser"
)

// BrowserAgentProvider 浏览器代理状态提供者接口（由 ChatBot 实现，避免循环依赖）
type BrowserAgentProvider interface {
	// GetBrowserAgentState 返回浏览器代理完整状态（含步骤日志、最新截图）
	GetBrowserAgentState() map[string]any
}

func (s *Server) SetBrowserAgentProvider(p BrowserAgentProvider) {
	s.browserAgentProvider = p
}

// handleBrowserAgentState 返回浏览器代理当前状态快照
func (s *Server) handleBrowserAgentState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.browserAgentProvider == nil {
		jsonResponse(w, map[string]any{
			"success": false,
			"message": "浏览器代理未启用",
		})
		return
	}
	jsonResponse(w, map[string]any{
		"success": true,
		"state":   withRealBrowserFlag(s.browserAgentProvider.GetBrowserAgentState()),
	})
}

// handleBrowserAgentView 显式控制双面板真浏览器面板的显隐
// 前端在进入/离开浏览器代理页时调用，避免用 SSE 连接生命周期驱动（否则启动页会误显示、切页后异常消失）
func (s *Server) handleBrowserAgentView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	visible := r.URL.Query().Get("visible")
	browser.SetDuoBrowserVisible(visible == "1")
	jsonResponse(w, map[string]any{
		"success": true,
		"visible": visible == "1",
	})
}

// handleBrowserAgentStream 浏览器代理实时状态 SSE 流
// 前端"正在查看"时每秒推一帧状态（含最新截图），页面切走后停止推送
func (s *Server) handleBrowserAgentStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.browserAgentProvider == nil {
		jsonError(w, http.StatusOK, "browser agent disabled")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		jsonError(w, http.StatusInternalServerError, "SSE not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	fmt.Fprintf(w, ": ok\n\n")
	flusher.Flush()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	// 先推一帧当前状态
	pushBrowserAgentState(w, flusher, s.browserAgentProvider.GetBrowserAgentState())

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pushBrowserAgentState(w, flusher, s.browserAgentProvider.GetBrowserAgentState())
		}
	}
}

// withRealBrowserFlag 给状态快照补充"是否处于双面板真浏览器模式"标记，
// 供前端据此隐藏页面内旧的投屏预览（因为右侧已是真浏览器，投屏冗余）
func withRealBrowserFlag(state map[string]any) map[string]any {
	if state == nil {
		state = map[string]any{}
	}
	state["real_browser"] = browser.DuoActive()
	return state
}

// pushBrowserAgentState 以 {state: ...} 格式推送一帧状态
func pushBrowserAgentState(w http.ResponseWriter, flusher http.Flusher, state map[string]any) {
	data, err := json.Marshal(map[string]any{"state": withRealBrowserFlag(state)})
	if err != nil {
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}
