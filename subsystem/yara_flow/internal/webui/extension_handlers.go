package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"YaraFlow/internal/extension"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// extensionAuthMiddleware 验证扩展模块的 JWT 令牌
// 从 Authorization: Bearer <token> 中提取并验证
func extensionAuthMiddleware(mgr *extension.Manager, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if authHeader := r.Header.Get("Authorization"); authHeader != "" {
			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				token = parts[1]
			}
		}
		if token == "" {
			token = r.URL.Query().Get("token")
		}

		if token == "" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{
				"error":   true,
				"message": "缺少扩展模块认证令牌",
			})
			return
		}

		moduleID, err := mgr.VerifyToken(token)
		if err != nil {
			logger.Sugar.Warnw("[Extension] 令牌验证失败", "error", err)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{
				"error":   true,
				"message": "扩展模块令牌无效或已过期",
			})
			return
		}

		// 认证成功是例行事件（心跳、每次 llm-chat/llm-vision 调用都会触发），不逐条打印，避免刷屏；
		// 认证失败已在上面记录，需要排查时看失败日志即可。
		_ = moduleID
		next(w, r)
	}
}

// handleExtensionRegister 处理扩展模块注册
// POST /api/extensions/register
func (s *Server) handleExtensionRegister(w http.ResponseWriter, r *http.Request) {
	if s.extensionManager == nil {
		jsonError(w, http.StatusServiceUnavailable, "扩展模块管理器未初始化")
		return
	}

	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req extension.RegistrationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	resp, err := s.extensionManager.RegisterModule(req)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	jsonResponse(w, resp)
}

// handleExtensionList 列出所有已注册扩展模块
// GET /api/extensions/list
func (s *Server) handleExtensionList(w http.ResponseWriter, r *http.Request) {
	if s.extensionManager == nil {
		jsonError(w, http.StatusServiceUnavailable, "扩展模块管理器未初始化")
		return
	}

	modules := s.extensionManager.ListModules()
	jsonResponse(w, map[string]any{
		"modules": modules,
		"total":   len(modules),
	})
}

// handleExtensionDiscovered 列出 extensions/ 目录下所有已安装模块（含未启动的）
// GET /api/extensions/discovered
func (s *Server) handleExtensionDiscovered(w http.ResponseWriter, r *http.Request) {
	if s.extensionManager == nil {
		jsonError(w, http.StatusServiceUnavailable, "扩展模块管理器未初始化")
		return
	}
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}

	modules := s.extensionManager.DiscoverModules()
	jsonResponse(w, map[string]any{
		"modules": modules,
		"total":   len(modules),
	})
}

// handleExtensionRoute 处理扩展模块相关路由
// GET /api/extensions/{id}/status
// GET /api/extensions/{id}/frontend
// GET /api/extensions/{id}/panel/*
func (s *Server) handleExtensionRoute(w http.ResponseWriter, r *http.Request) {
	if s.extensionManager == nil {
		jsonError(w, http.StatusServiceUnavailable, "扩展模块管理器未初始化")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/extensions/")

	// 排除单独注册的回调路径
	if path == "messages/send" || path == "planner/notify" || path == "token-report" {
		http.NotFound(w, r)
		return
	}

	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}

	moduleID := parts[0]
	action := parts[1]

	switch action {
	case "status":
		s.handleExtensionStatus(w, r, moduleID)
	case "frontend":
		s.handleExtensionFrontend(w, r, moduleID)
	case "panel":
		subPath := ""
		if len(parts) >= 3 {
			subPath = parts[2]
		}
		s.handleExtensionPanelProxy(w, r, moduleID, subPath)
	case "api":
		subPath := ""
		if len(parts) >= 3 {
			subPath = parts[2]
		}
		s.handleExtensionAPIProxy(w, r, moduleID, subPath)
	case "llm-chat":
		s.handleExtensionLLMChat(w, r, moduleID)
	case "llm-vision":
		// 识图描述：扩展把截图交给主程序识图模型池，返回人对屏幕画面的文字描述
		s.handleExtensionLLMVision(w, r, moduleID)
	case "heartbeat":
		// 扩展进程心跳：转发到扩展管理器更新在线状态
		s.handleExtensionHeartbeat(w, r, moduleID)
	case "start":
		// 前端扩展模块开关：手动拉起子进程
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
			return
		}
		if err := s.extensionManager.StartModule(moduleID); err != nil {
			logger.Sugar.Errorw("[Extension] 手动启动失败", "id", moduleID, "error", err)
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true})
	case "stop":
		// 前端扩展模块开关：停止子进程
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
			return
		}
		if err := s.extensionManager.StopModule(moduleID); err != nil {
			logger.Sugar.Errorw("[Extension] 手动停止失败", "id", moduleID, "error", err)
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true})
	default:
		http.NotFound(w, r)
	}
}

// handleExtensionHeartbeat 处理扩展进程心跳，更新在线状态
func (s *Server) handleExtensionHeartbeat(w http.ResponseWriter, r *http.Request, moduleID string) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if s.extensionManager == nil {
		jsonError(w, http.StatusServiceUnavailable, "扩展模块管理器未初始化")
		return
	}
	s.extensionManager.UpdateModuleStatus(moduleID, extension.StatusOnline)
	jsonResponse(w, map[string]any{"status": "ok"})
}

// handleExtensionStatus 获取模块状态
func (s *Server) handleExtensionStatus(w http.ResponseWriter, _ *http.Request, moduleID string) {
	mod, err := s.extensionManager.GetModule(moduleID)
	if err != nil {
		jsonError(w, http.StatusNotFound, err.Error())
		return
	}

	jsonResponse(w, map[string]any{
		"id":          mod.ID,
		"name":        mod.Name,
		"description": mod.Description,
		"version":     mod.Version,
		"status":      mod.Status,
		"last_seen":   mod.LastSeenAt,
	})
}

// handleExtensionFrontend 返回模块前端面板信息
func (s *Server) handleExtensionFrontend(w http.ResponseWriter, _ *http.Request, moduleID string) {
	frontend, err := s.extensionManager.GetModuleFrontend(moduleID)
	if err != nil {
		jsonError(w, http.StatusNotFound, err.Error())
		return
	}

	jsonResponse(w, frontend)
}

// handleExtensionPanelProxy 代理前端面板请求到扩展模块
// 使用手动 HTTP 转发替代 httputil.ReverseProxy，避免隐式行为导致的连接问题
func (s *Server) handleExtensionPanelProxy(w http.ResponseWriter, r *http.Request, moduleID, _ string) {
	mod, err := s.extensionManager.GetModule(moduleID)
	if err != nil {
		http.Error(w, "模块未找到", http.StatusNotFound)
		return
	}

	if mod.Status != extension.StatusOnline {
		http.Error(w, "模块离线", http.StatusServiceUnavailable)
		return
	}

	// 构建目标路径：去掉 /api/extensions/{id}/panel 前缀
	prefix := "/api/extensions/" + moduleID + "/panel"
	targetPath := "/" + strings.TrimPrefix(r.URL.Path, prefix)
	targetPath = strings.TrimLeft(targetPath, "/")

	// 构建目标 URL（避免 targetPath 为空时产生双斜杠）
	targetURL := fmt.Sprintf("http://127.0.0.1:%d/", mod.Port)
	if targetPath != "" {
		targetURL += targetPath
	}
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	// 创建转发请求
	// ★ 使用 context.Background() 而非 r.Context()，
	// 防止浏览器端断开连接时取消代理请求（导致 "context canceled" 错误）
	proxyReq, err := http.NewRequestWithContext(context.Background(), r.Method, targetURL, r.Body)
	if err != nil {
		logger.Sugar.Errorw("[Extension] 创建代理请求失败", "module_id", moduleID, "error", err)
		http.Error(w, "代理请求创建失败", http.StatusInternalServerError)
		return
	}

	// 复制原始请求头（排除 hop-by-hop 头）
	copyHeaders(proxyReq.Header, r.Header)

	// 发送请求
	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Do(proxyReq)
	if err != nil {
		logger.Sugar.Errorw("[Extension] 代理请求失败",
			"module_id", moduleID, "target", targetURL, "error", err)
		http.Error(w, "扩展模块连接失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// 复制响应头
	copyHeaders(w.Header(), resp.Header)
	// 清除 X-Frame-Options，扩展面板需要被嵌入 iframe 中
	// corsMiddleware 会设置 DENY，但面板路由必须允许 frame 加载
	w.Header().Del("X-Frame-Options")
	w.WriteHeader(resp.StatusCode)

	// 复制响应体
	io.Copy(w, resp.Body)
}

// handleExtensionAPIProxy 代理前端面板的 API 请求到扩展模块
// 路径格式：/api/extensions/{id}/api/{rest...}
func (s *Server) handleExtensionAPIProxy(w http.ResponseWriter, r *http.Request, moduleID, subPath string) {
	mod, err := s.extensionManager.GetModule(moduleID)
	if err != nil {
		http.Error(w, "模块未找到", http.StatusNotFound)
		return
	}

	if mod.Status != extension.StatusOnline {
		http.Error(w, "模块离线", http.StatusServiceUnavailable)
		return
	}

	// 构建目标 URL：/api/{rest...}
	targetURL := fmt.Sprintf("http://127.0.0.1:%d/api/%s", mod.Port, subPath)
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	// 创建转发请求
	// ★ 使用 context.Background() 而非 r.Context()，防止 context canceled
	proxyReq, err := http.NewRequestWithContext(context.Background(), r.Method, targetURL, r.Body)
	if err != nil {
		logger.Sugar.Errorw("[Extension] 创建 API 代理请求失败", "module_id", moduleID, "error", err)
		http.Error(w, "代理请求创建失败", http.StatusInternalServerError)
		return
	}

	// 复制原始请求头
	copyHeaders(proxyReq.Header, r.Header)

	// 发送请求
	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Do(proxyReq)
	if err != nil {
		logger.Sugar.Errorw("[Extension] API 代理请求失败",
			"module_id", moduleID, "target", targetURL, "error", err)
		http.Error(w, "扩展模块 API 连接失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// 复制响应头
	copyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	// 复制响应体
	io.Copy(w, resp.Body)
}

// copyHeaders 复制 HTTP 头，排除 hop-by-hop 头
func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		// 跳过 hop-by-hop 头
		lower := strings.ToLower(key)
		if lower == "connection" || lower == "keep-alive" || lower == "proxy-connection" ||
			lower == "transfer-encoding" || lower == "te" || lower == "trailer" ||
			lower == "upgrade" {
			continue
		}
		for _, v := range values {
			dst.Add(key, v)
		}
	}
}

// handleExtensionLLMChat 扩展模块通用 LLM 调用端点
// POST /api/extensions/{id}/llm-chat
// 所有扩展模块共用此端点，通过 model_pool 参数选择主程序的模型池
// 使用扩展 JWT 认证（由 server.go 路由层面的 extensionAuthMiddleware 保证）
func (s *Server) handleExtensionLLMChat(w http.ResponseWriter, r *http.Request, moduleID string) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req struct {
		Content   string                 `json:"content"`
		History   []LocalChatHistoryItem `json:"history"`
		ModelPool string                 `json:"model_pool"` // replyer/tool_use/memory/planner
		ImageB64  string                 `json:"image_b64"`  // 可选：单张截图像素（兼容旧扩展；多轮请用 vision_parts）
		// VisionParts 多轮视觉决策的多段消息（方案1：系统提示 + 多张历史截图 + 动作历史）。
		// 每段可含 text 和/或 image_b64；扩展据此把最近 N 张截图一次发给决策模型。
		VisionParts []struct {
			Role     string `json:"role"`
			Text     string `json:"text,omitempty"`
			ImageB64 string `json:"image_b64,omitempty"`
		} `json:"vision_parts,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	if req.Content == "" && len(req.VisionParts) == 0 {
		jsonError(w, http.StatusBadRequest, "消息内容不能为空")
		return
	}

	// 默认使用 tool_use 池
	pool := req.ModelPool
	if pool == "" {
		pool = "tool_use"
	}

	// 验证池名称（vlm 为识图模型池：多模态看图决策；office 为办公循环）
	validPools := map[string]bool{"replyer": true, "tool_use": true, "memory": true, "planner": true, "vlm": true, "office": true}
	if !validPools[pool] {
		jsonError(w, http.StatusBadRequest, "无效的模型池: "+pool+"，支持: replyer, tool_use, vlm, memory, planner, office")
		return
	}

	// 使用 RandomModelProvider 直接调用 LLM
	provider := llm.NewRandomModelProvider(pool)

	// 构建历史消息列表
	history := make([]llm.ChatMessage, 0, len(req.History))
	for _, h := range req.History {
		history = append(history, llm.ChatMessage{Role: h.Role, Content: h.Content})
	}

	var reply string
	var err error
	if len(req.VisionParts) > 0 {
		// 多轮视觉决策（方案1）：一次携带系统提示 + 最近多张历史截图 + 动作历史
		parts := make([]llm.VisionPart, 0, len(req.VisionParts))
		for _, vp := range req.VisionParts {
			parts = append(parts, llm.VisionPart{Role: vp.Role, Text: vp.Text, ImageB64: vp.ImageB64})
		}
		reply, err = provider.ChatWithImages(parts)
	} else if req.ImageB64 != "" {
		// 多模态决策：单张截图随请求发给支持视觉的决策模型（兼容旧扩展）
		imageData, decErr := decodeImageBase64(req.ImageB64)
		if decErr != nil {
			jsonError(w, http.StatusBadRequest, "图片解码失败: "+decErr.Error())
			return
		}
		reply, err = provider.ChatWithImage(history, imageData, req.Content)
	} else {
		full := append(history, llm.ChatMessage{Role: "user", Content: req.Content})
		reply, err = provider.Chat(full)
	}
	if err != nil {
		logger.Sugar.Errorw("[Extension] 扩展模块 LLM 调用失败",
			"module_id", moduleID, "pool", pool, "error", err)
		jsonError(w, http.StatusInternalServerError, "LLM 调用失败: "+err.Error())
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"reply":   reply,
	})
}

// handleExtensionLLMVision 扩展模块识图描述端点
// POST /api/extensions/{id}/llm-vision
// 电脑操作扩展在模型需要看屏幕画面时调用：把压缩截图交给主程序识图模型池(vlm)，
// 识图模型返回对屏幕画面的文字描述，供决策模型理解画面，避免每轮决策都传图。
func (s *Server) handleExtensionLLMVision(w http.ResponseWriter, r *http.Request, moduleID string) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req struct {
		ImageB64 string `json:"image_b64"` // 必填：压缩后的屏幕截图像素
		Prompt   string `json:"prompt"`    // 可选：要求模型描述画面的指引
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.ImageB64 == "" {
		jsonError(w, http.StatusBadRequest, "缺少 image_b64")
		return
	}

	imageData, decErr := decodeImageBase64(req.ImageB64)
	if decErr != nil {
		jsonError(w, http.StatusBadRequest, "图片解码失败: "+decErr.Error())
		return
	}

	// 识图池：默认指令保持 center/bbox 格式；扩展可额外传 prompt（如结合任务直接定位目标）。
	// 扩展传入的额外要求会附加在默认指令后，避免覆盖 center/bbox 格式约定。
	basePrompt := `你是电脑屏幕画面识别器。请把这张屏幕截图解析成可操作元素的清单，并直接指出每个元素的点击位置。
对每个可点击/可操作元素（按钮、菜单项、输入框、标签、图标入口等）输出一行，格式严格如下：
序号|类型|可见文字|center:x,y|bbox:x1,y1,x2,y2
其中：
- center:x,y 是该元素上最适合点击的位置（0-1000 归一化，基于整张截图宽高），必须落在元素的可点击区域内，越精确越好；
- bbox:x1,y1,x2,y2 是该元素外接框的归一化坐标（0-1000），左上(x1,y1) 右下(x2,y2)。
示例：
1|按钮|一条龙|center:320,435|bbox:284,423,357,444
2|输入框|无|center:500,425|bbox:300,400,700,450
最后单独一行输出画面状态概述：当前是什么应用/页面、主要布局。只输出上述清单与概述，不要其他解释。`
	prompt := basePrompt
	if extra := strings.TrimSpace(req.Prompt); extra != "" {
		prompt = basePrompt + "\n" + extra
	}

	// 识图模型池(vlm)：洗牌后依次尝试支持图像的识图模型
	visionProvider := llm.NewRandomVisionProvider("vlm")
	desc, err := visionProvider.DescribeImage(imageData, prompt)
	if err != nil {
		logger.Sugar.Errorw("[Extension] 扩展模块识图失败", "module_id", moduleID, "error", err)
		jsonError(w, http.StatusInternalServerError, "识图失败: "+err.Error())
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"reply":   desc,
	})
}

// handleExtensionSendMessage 处理扩展模块发送消息回调
func (s *Server) handleExtensionSendMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req extension.SendMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	if err := s.extensionManager.SendMessage(req.SessionID, req.GroupID, req.MessageType, req.Content, req.FilePath); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}

	jsonResponse(w, map[string]any{"success": true})
}

// handleExtensionPlannerNotify 处理扩展模块的 Planner 通知回调
func (s *Server) handleExtensionPlannerNotify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req extension.PlannerNotifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	s.extensionManager.NotifyPlanner(req.SessionID, req.Content)

	// 同时广播系统通知给前端（纯内存，不落盘）
	s.extensionManager.BroadcastNotification(extension.SystemNotification{
		Type:      "tool_result",
		Content:   req.Content,
		ModuleID:  "com.yaraflow.music-dlc",
		Timestamp: time.Now().Format(time.RFC3339),
	})

	jsonResponse(w, map[string]any{"success": true})
}

// handleExtensionNotificationsStream SSE 端点：推送系统通知给前端
func (s *Server) handleExtensionNotificationsStream(w http.ResponseWriter, r *http.Request) {
	if s.extensionManager == nil {
		http.Error(w, "扩展模块管理器未初始化", http.StatusServiceUnavailable)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "不支持 SSE", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	// 解除 WriteTimeout 限制
	fmt.Fprintf(w, ": ok\n\n")
	flusher.Flush()
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	ch := s.extensionManager.SubscribeNotifications()
	defer s.extensionManager.UnsubscribeNotifications(ch)

	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()

	notify := r.Context().Done()
	for {
		select {
		case <-notify:
			return
		case <-heartbeat.C:
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case notif := <-ch:
			data, _ := json.Marshal(notif)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// handleExtensionTokenReport 处理扩展模块的 Token 上报
func (s *Server) handleExtensionTokenReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req extension.TokenReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	s.extensionManager.ReportToken(req.ModuleID, req.ModelName, req.PromptTokens, req.CompletionTokens)
	jsonResponse(w, map[string]any{"success": true})
}
