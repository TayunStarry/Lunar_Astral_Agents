package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/mcp"
)

// handleMcpServers 处理 /api/mcp/servers（GET 列表 / POST 新增）
func (s *Server) handleMcpServers(w http.ResponseWriter, r *http.Request) {
	if s.mcpManager == nil {
		jsonError(w, 500, "MCP 管理器未初始化")
		return
	}
	switch r.Method {
	case "GET":
		jsonResponse(w, map[string]any{
			"servers": s.mcpManager.List(),
			"count":   len(s.mcpManager.List()),
		})
	case "POST":
		var sv mcp.Server
		if err := json.NewDecoder(r.Body).Decode(&sv); err != nil {
			jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		if err := s.mcpManager.Add(r.Context(), sv); err != nil {
			jsonError(w, 400, err.Error())
			return
		}
		logger.Sugar.Infow("[WebUI] 新增 MCP 服务器", "id", sv.ID)
		jsonResponse(w, map[string]any{
			"success": true,
			"server":  sv,
		})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleMcpServerAction 处理 /api/mcp/servers/{id}/...（PUT 更新 / DELETE 删除 / tools / call）
func (s *Server) handleMcpServerAction(w http.ResponseWriter, r *http.Request) {
	if s.mcpManager == nil {
		jsonError(w, 500, "MCP 管理器未初始化")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/mcp/servers/"), "/")
	if len(parts) < 1 || parts[0] == "" {
		jsonError(w, 400, "缺少服务器 ID")
		return
	}
	id := parts[0]
	action := ""
	if len(parts) >= 2 {
		action = parts[1]
	}

	switch r.Method {
	case "PUT":
		if len(parts) != 1 {
			jsonError(w, 400, "URL 路径不合法")
			return
		}
		var sv mcp.Server
		if err := json.NewDecoder(r.Body).Decode(&sv); err != nil {
			jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		if sv.ID == "" {
			sv.ID = id
		}
		if sv.ID != id {
			jsonError(w, 400, "ID 不匹配")
			return
		}
		if err := s.mcpManager.Update(r.Context(), sv); err != nil {
			jsonError(w, 400, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "server": sv})
		return
	case "DELETE":
		if len(parts) != 1 {
			jsonError(w, 400, "URL 路径不合法")
			return
		}
		if err := s.mcpManager.Delete(id); err != nil {
			jsonError(w, 400, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true})
		return
	}

	// action 路由
	switch action {
	case "tools":
		if r.Method != "GET" {
			jsonError(w, 405, "Method not allowed")
			return
		}
		tools, ok := s.mcpManager.ServerTools(id)
		if !ok {
			jsonError(w, 404, fmt.Sprintf("服务器 %s 未找到", id))
			return
		}
		jsonResponse(w, map[string]any{
			"server": id,
			"tools":  tools,
			"count":  len(tools),
		})
	case "call":
		if r.Method != "POST" {
			jsonError(w, 405, "Method not allowed")
			return
		}
		var req struct {
			ToolName string         `json:"tool_name"`
			Args     map[string]any `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		// WebUI 侧测试调用：视为私聊（groupID 空），仅当白名单为空才放行
		result, err := s.mcpManager.Call(ctx, id, req.ToolName, req.Args, "")
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{
			"success": true,
			"result":  result,
		})
	default:
		jsonError(w, 404, "未知操作")
	}
}
