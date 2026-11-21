package webui

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// handleLocalChat 本地聊天 API
// POST /api/local-chat
// 上下文由服务端按会话读取，请求只带本轮内容与附件。
func (s *Server) handleLocalChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, 405, "Method not allowed")
		return
	}

	var req LocalChatRequest
	if err := readJSON(r, &req); err != nil {
		jsonError(w, 400, "JSON 解析失败")
		return
	}
	if strings.TrimSpace(req.Content) == "" && len(req.Attachments) == 0 {
		jsonError(w, 400, "消息内容不能为空")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}

	result, err := s.localChatProvider.LocalChat(r.Context(), req)
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}

	resp := map[string]any{
		"success":        true,
		"reply":          result.Reply,
		"session_id":     result.SessionID,
		"turn_id":        result.TurnID,
		"status":         result.Status,
		"source":         result.Source,
		"caller_context": result.CallerContext,
		"action_hint":    result.ActionHint,
		"attachments":    result.Attachments,
		"tool_trace":     result.ToolTrace,
	}
	if result.CreatedAt > 0 {
		resp["created_at"] = result.CreatedAt
	}
	jsonResponse(w, resp)
}

// handleLocalChatHistory GET 返回历史，DELETE 清空上下文并写 clear marker。
func (s *Server) handleLocalChatHistory(w http.ResponseWriter, r *http.Request) {
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	switch r.Method {
	case http.MethodGet:
		limit := 60
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		items, err := s.localChatProvider.LocalChatHistory(r.Context(), sessionID, limit)
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "items": items})
	case http.MethodDelete:
		if err := s.localChatProvider.ClearLocalChatHistory(r.Context(), sessionID); err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleLocalChatStatus GET 返回当前 running/waiting 状态。
func (s *Server) handleLocalChatStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	status, err := s.localChatProvider.LocalChatStatus(r.Context(), sessionID)
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "status": status})
}

// handleLocalChatUpload POST multipart 上传本地聊天图片/语音。
func (s *Server) handleLocalChatUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	file, header, err := r.FormFile("file")
	if err != nil {
		jsonError(w, 400, "读取上传文件失败")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || len(data) == 0 {
		jsonError(w, 400, "上传文件为空")
		return
	}
	item, err := s.localChatProvider.UploadLocalChatMedia(r.Context(), header.Filename, header.Header.Get("Content-Type"), data)
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "item": item})
}

// handleLocalChatMedia GET 读取本地聊天媒体文件。
func (s *Server) handleLocalChatMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	mediaID := strings.TrimPrefix(r.URL.Path, "/api/local-chat/media/")
	mediaID = strings.TrimSpace(strings.Split(mediaID, "/")[0])
	if mediaID == "" {
		jsonError(w, 400, "缺少媒体 ID")
		return
	}
	data, contentType, err := s.localChatProvider.ReadLocalChatMedia(r.Context(), mediaID)
	if err != nil {
		jsonError(w, 404, "媒体不存在")
		return
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, mediaID, time.Time{}, bytes.NewReader(data))
}

// handleLocalChatMCP GET 查看本地 MCP 开关，PUT 切换总开关。
func (s *Server) handleLocalChatMCP(w http.ResponseWriter, r *http.Request) {
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	switch r.Method {
	case http.MethodGet:
		state, err := s.localChatProvider.LocalChatMCPState(r.Context())
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "state": state})
	case http.MethodPut:
		var req struct {
			AllowMCPTools bool `json:"allow_mcp_tools"`
		}
		if err := readJSON(r, &req); err != nil {
			jsonError(w, 400, "JSON 解析失败")
			return
		}
		if err := s.localChatProvider.SetLocalChatMCPEnabled(r.Context(), req.AllowMCPTools); err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "message": "已切换本地 MCP 总开关（仅当前运行实例生效）"})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleLocalChatMCPServer PUT 切换单个 MCP 服务器的本地投放。
func (s *Server) handleLocalChatMCPServer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	serverID := strings.TrimPrefix(r.URL.Path, "/api/local-chat/mcp/servers/")
	serverID = strings.TrimSpace(strings.Split(serverID, "/")[0])
	if serverID == "" {
		jsonError(w, 400, "缺少服务器 ID")
		return
	}
	var req struct {
		LocalEnabled bool `json:"local_enabled"`
	}
	if err := readJSON(r, &req); err != nil {
		jsonError(w, 400, "JSON 解析失败")
		return
	}
	if err := s.localChatProvider.SetLocalChatMCPServerEnabled(r.Context(), serverID, req.LocalEnabled); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true})
}

// handleLocalChatIdentity GET 读取身份配置，PUT 保存身份配置。
func (s *Server) handleLocalChatIdentity(w http.ResponseWriter, r *http.Request) {
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	switch r.Method {
	case http.MethodGet:
		identity, err := s.localChatProvider.LocalChatIdentity(r.Context())
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "identity": identity})
	case http.MethodPut:
		var req LocalChatIdentity
		if err := readJSON(r, &req); err != nil {
			jsonError(w, 400, "JSON 解析失败")
			return
		}
		identity, err := s.localChatProvider.SetLocalChatIdentity(r.Context(), req)
		if err != nil {
			jsonError(w, 400, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "identity": identity})
	default:
		jsonError(w, 405, "Method not allowed")
		return
	}
}

// handleLocalChatOffice GET 读取办公区选择，PUT 保存办公区。
func (s *Server) handleLocalChatOffice(w http.ResponseWriter, r *http.Request) {
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	switch r.Method {
	case http.MethodGet:
		office, err := s.localChatProvider.LocalChatOffice(r.Context())
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "office": office})
	case http.MethodPut:
		var req LocalChatOffice
		if err := readJSON(r, &req); err != nil {
			jsonError(w, 400, "JSON 解析失败")
			return
		}
		office, err := s.localChatProvider.SetLocalChatOffice(r.Context(), req)
		if err != nil {
			jsonError(w, 400, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "office": office})
	default:
		jsonError(w, 405, "Method not allowed")
		return
	}
}

// handleLocalChatCancel POST 取消当前回合/等待。
func (s *Server) handleLocalChatCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, 405, "Method not allowed")
		return
	}
	if s.localChatProvider == nil {
		jsonError(w, 503, "本地聊天功能未初始化")
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if err := s.localChatProvider.CancelLocalChat(r.Context(), sessionID); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true})
}
