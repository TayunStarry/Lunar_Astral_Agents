package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/mcp"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/webui"
)

// LocalChat 本地私聊入口：走独立私聊内核，不经过群聊门控与 Planner。
func (bot *ChatBot) LocalChat(ctx context.Context, req webui.LocalChatRequest) (webui.LocalChatResult, error) {
	c := bot.config.LocalChat
	if !c.Enabled {
		return webui.LocalChatResult{}, fmt.Errorf("本地聊天未启用")
	}
	content := strings.TrimSpace(req.Content)
	attachments, attachmentContext := bot.resolveLocalChatAttachments(req.Attachments)
	if content == "" && len(attachments) == 0 {
		return webui.LocalChatResult{}, fmt.Errorf("消息内容不能为空")
	}
	session := bot.getPrivateChatSession()
	if session == nil {
		return webui.LocalChatResult{}, fmt.Errorf("本地聊天会话未初始化")
	}

	displayContent := content
	if displayContent == "" {
		displayContent = localChatAttachmentPlaceholder(attachments)
	}
	modelContent := content
	if attachmentContext != "" {
		if modelContent == "" {
			modelContent = attachmentContext
		} else {
			modelContent += "\n" + attachmentContext
		}
	}
	message := platform.Message{
		ID:         platform.GenerateMessageID(),
		SenderID:   c.UserID,
		SenderName: c.UserName,
		Platform:   "local",
		GroupID:    "",
		Content:    modelContent,
		Timestamp:  platform.NowMilliseconds(),
	}
	input := &privateChatInput{
		Content:        displayContent,
		ModelContent:   modelContent,
		UserText:       content,
		AttachmentText: attachmentContext,
		ClientMsgID:    req.ClientMsgID,
		Source:         req.Source,
		CallerContext:  req.CallerContext,
		ActionHint:     req.ActionHint,
		Attachments:    attachments,
		Message:        message,
		done:           make(chan privateChatResult, 1),
	}
	result := session.Submit(ctx, input)
	if result.Err != nil {
		if result.Status == privateStateCancelled {
			return webui.LocalChatResult{
				SessionID: result.SessionID,
				TurnID:    result.TurnID,
				Status:    "cancelled",
			}, nil
		}
		return webui.LocalChatResult{}, result.Err
	}
	return webui.LocalChatResult{
		Reply:         result.Reply,
		SessionID:     result.SessionID,
		TurnID:        result.TurnID,
		Status:        result.Status,
		Source:        result.Source,
		CallerContext: result.CallerContext,
		ActionHint:    result.ActionHint,
		Attachments:   result.Attachments,
		ToolTrace:     result.ToolTrace,
		CreatedAt:     result.CreatedAt,
	}, nil
}

// LocalChatHistory 返回本地私聊历史。
func (bot *ChatBot) LocalChatHistory(ctx context.Context, sessionID string, limit int) ([]webui.LocalChatHistoryItem, error) {
	scope := bot.privateChatScope(sessionID)
	session := bot.getPrivateChatSession()
	if history, err := storage.GetLocalChatHistory("local", scope, limit); err == nil {
		items := make([]webui.LocalChatHistoryItem, 0, len(history))
		for _, record := range history {
			role := "user"
			if record.SenderID == privateLocalBotID {
				role = "assistant"
			}
			items = append(items, webui.LocalChatHistoryItem{
				Role:        role,
				Content:     record.Content,
				Timestamp:   record.Timestamp,
				Attachments: localChatAttachmentsFromURLs(record.ImageURLs),
			})
		}
		return items, nil
	}
	if session != nil {
		messages := session.chat.GetLocalContextMessages(privateLocalBotID, limit, 0)
		items := make([]webui.LocalChatHistoryItem, 0, len(messages))
		for _, message := range messages {
			items = append(items, webui.LocalChatHistoryItem{Role: message.Role, Content: message.Content})
		}
		return items, nil
	}
	return []webui.LocalChatHistoryItem{}, nil
}

// ClearLocalChatHistory 清空本地私聊上下文并写入清空标记，长期记忆保留。
func (bot *ChatBot) ClearLocalChatHistory(ctx context.Context, sessionID string) error {
	session := bot.getPrivateChatSession()
	if session == nil {
		return fmt.Errorf("本地聊天会话未初始化")
	}
	if err := session.Clear(); err != nil {
		return err
	}
	scope := bot.privateChatScope(sessionID)
	if err := storage.AppendLocalClearMarker("local", scope, platform.NowMilliseconds()); err != nil {
		logger.Sugar.Warnw("[本地私聊] 写入清空标记失败", "error", err)
	}
	return nil
}

// LocalChatStatus 返回本地私聊当前状态。
func (bot *ChatBot) LocalChatStatus(ctx context.Context, sessionID string) (webui.LocalChatStatus, error) {
	session := bot.getPrivateChatSession()
	if session == nil {
		return webui.LocalChatStatus{}, fmt.Errorf("本地聊天会话未初始化")
	}
	status := session.Status()
	return webui.LocalChatStatus{
		State:         status.State,
		TurnID:        status.TurnID,
		WaitReason:    status.WaitReason,
		WaitRemaining: status.WaitRemaining,
		WaitUntil:     status.WaitUntil,
		WaitCount:     status.WaitCount,
	}, nil
}

func localChatAttachmentPlaceholder(attachments []webui.LocalChatAttachment) string {
	hasImage, hasAudio := false, false
	for _, att := range attachments {
		switch att.Kind {
		case "audio":
			hasAudio = true
		default:
			hasImage = true
		}
	}
	switch {
	case hasAudio && hasImage:
		return "[图片/语音]"
	case hasAudio:
		return "[语音]"
	case hasImage:
		return "[图片]"
	default:
		return ""
	}
}

func localChatAttachmentsFromURLs(urls []string) []webui.LocalChatAttachment {
	if len(urls) == 0 {
		return nil
	}
	attachments := make([]webui.LocalChatAttachment, 0, len(urls))
	for _, url := range urls {
		url = strings.TrimSpace(url)
		if url == "" {
			continue
		}
		kind := "image"
		lower := strings.ToLower(url)
		if strings.Contains(lower, "/api/emoji/file") {
			kind = "emoji"
		} else if strings.Contains(lower, "/api/local-chat/media/") {
			kind = localChatMediaKindFromURL(lower)
		}
		mediaID := ""
		if kind != "emoji" {
			const mediaPrefix = "/api/local-chat/media/"
			if idx := strings.Index(url, mediaPrefix); idx >= 0 {
				mediaID = strings.TrimSpace(url[idx+len(mediaPrefix):])
				if q := strings.Index(mediaID, "?"); q >= 0 {
					mediaID = mediaID[:q]
				}
			}
		}
		attachments = append(attachments, webui.LocalChatAttachment{Kind: kind, URL: url, MediaID: mediaID})
	}
	return attachments
}

func localChatMediaKindFromURL(url string) string {
	lower := strings.ToLower(url)
	switch {
	case strings.Contains(lower, ".mp3"), strings.Contains(lower, ".wav"), strings.Contains(lower, ".ogg"),
		strings.Contains(lower, ".amr"), strings.Contains(lower, ".silk"), strings.Contains(lower, ".m4a"),
		strings.Contains(lower, ".webm"):
		return "audio"
	default:
		return "image"
	}
}

// UploadLocalChatMedia 上传本地聊天媒体；具体实现见 private_chat_media.go。
func (bot *ChatBot) UploadLocalChatMedia(ctx context.Context, filename, contentType string, data []byte) (webui.LocalChatAttachment, error) {
	return bot.uploadLocalChatMedia(ctx, filename, contentType, data)
}

// ReadLocalChatMedia 读取本地聊天媒体文件。
func (bot *ChatBot) ReadLocalChatMedia(ctx context.Context, mediaID string) ([]byte, string, error) {
	return bot.readLocalChatMedia(ctx, mediaID)
}

// LocalChatMCPState 返回本地聊天 MCP 总开关与服务器匹配状态。
func (bot *ChatBot) LocalChatMCPState(ctx context.Context) (webui.LocalChatMCPState, error) {
	state := webui.LocalChatMCPState{
		AllowMCPTools: bot.config.LocalChat.AllowMCPTools,
		Servers:       []webui.LocalChatMCPServerInfo{},
	}
	if bot.mcpManager == nil {
		return state, nil
	}
	provider, ok := bot.mcpManager.(interface {
		LocalServers() []mcp.LocalServerInfo
	})
	if !ok {
		return state, nil
	}
	for _, server := range provider.LocalServers() {
		state.Servers = append(state.Servers, webui.LocalChatMCPServerInfo{
			ID:           server.ID,
			Name:         server.Name,
			Enabled:      server.Enabled,
			LocalEnabled: server.LocalEnabled,
			Status:       server.Status,
			ToolCount:    server.ToolCount,
		})
	}
	return state, nil
}

// SetLocalChatMCPEnabled 切换本地聊天 MCP 总开关；只影响当前运行实例。
func (bot *ChatBot) SetLocalChatMCPEnabled(_ context.Context, enabled bool) error {
	bot.config.LocalChat.AllowMCPTools = enabled
	logger.Sugar.Infow("[本地私聊] MCP 总开关已切换", "enabled", enabled)
	return nil
}

// SetLocalChatMCPServerEnabled 切换单个 MCP 服务器的本地投放开关。
func (bot *ChatBot) SetLocalChatMCPServerEnabled(ctx context.Context, serverID string, enabled bool) error {
	if bot.mcpManager == nil {
		return fmt.Errorf("MCP 管理器未初始化")
	}
	provider, ok := bot.mcpManager.(interface {
		SetLocalEnvironment(context.Context, string, bool) error
	})
	if !ok {
		return fmt.Errorf("MCP 管理器不支持本地环境切换")
	}
	logger.Sugar.Infow("[本地私聊] MCP 服务器本地开关已切换",
		"server_id", serverID, "local_enabled", enabled)
	return provider.SetLocalEnvironment(ctx, serverID, enabled)
}

// CancelLocalChat 取消当前本地私聊回合。
func (bot *ChatBot) CancelLocalChat(ctx context.Context, sessionID string) error {
	session := bot.getPrivateChatSession()
	if session == nil {
		return fmt.Errorf("本地聊天会话未初始化")
	}
	return session.Cancel()
}

// InjectLocalSystemEvent 把系统事件投回本地私聊会话，由私聊内核自然回复。
func (bot *ChatBot) InjectLocalSystemEvent(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	session := bot.getPrivateChatSession()
	if session == nil {
		return
	}
	c := bot.config.LocalChat
	input := &privateChatInput{
		Content: "【系统通知】" + text,
		Source:  "system",
		Message: platform.Message{
			ID:         platform.GenerateMessageID(),
			SenderID:   c.UserID,
			SenderName: "系统通知",
			Platform:   "local",
			Timestamp:  platform.NowMilliseconds(),
		},
		done: make(chan privateChatResult, 1),
	}
	go func() {
		// M7：系统通知不再静默丢弃。队列满（errPrivateQueueFull）时最多重试 5 次，
		// 仍失败就记 Warn 标记"未送达"，不再吞掉返回值。
		// 只对队列满重试：超时/取消时消息可能已经在队列里，重试会造成重复投递。
		preview := text
		if r := []rune(preview); len(r) > 80 {
			preview = string(r[:80])
		}
		for attempt := 1; attempt <= 5; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.TurnTimeoutSec)*time.Second)
			res := session.Submit(ctx, input)
			cancel()
			if res.Err == nil {
				return
			}
			if errors.Is(res.Err, errPrivateQueueFull) && attempt < 5 {
				time.Sleep(2 * time.Second)
				continue
			}
			logger.Sugar.Warnw("[本地私聊] 系统通知未送达",
				"attempt", attempt, "turn_id", res.TurnID, "error", res.Err, "preview", preview)
			return
		}
	}()
}

func (bot *ChatBot) privateChatScope(sessionID string) string {
	if strings.HasPrefix(sessionID, chat.LocalSessionPrefix) {
		return sessionID
	}
	userID := bot.config.LocalChat.UserID
	if userID == "" {
		userID = "local_user"
	}
	return chat.LocalSessionPrefix + userID
}

func (bot *ChatBot) getPrivateChatSession() *privateChatSession {
	bot.privateChatMu.Lock()
	defer bot.privateChatMu.Unlock()
	if bot.privateChatSessions == nil {
		bot.privateChatSessions = make(map[string]*privateChatSession)
	}
	userID := bot.config.LocalChat.UserID
	if userID == "" {
		userID = "local_user"
	}
	sessionID := chat.LocalSessionPrefix + userID
	if session := bot.privateChatSessions[sessionID]; session != nil {
		return session
	}
	chatSession := chat.DefaultChatManager.GetOrCreateSession(sessionID, userID, "")
	// 复用已有的历史压缩逻辑；私聊只额外做条数/字符裁剪。
	chatSession.SetLLMProvider(bot.toolLLMProvider)
	// M9：内存上下文缺失（首次启动 / sessions.json 未保存正文）时，从 storage 回灌最近消息，
	// 与群聊"上下文优先、storage 兜底"的口径保持一致。
	if chatSession.ContextMessageCount() == 0 {
		if records, err := storage.GetLocalChatHistory("local", sessionID, bot.config.LocalChat.ContextMessages); err == nil && len(records) > 0 {
			messages := make([]*platform.ProcessedMessage, 0, len(records))
			// storage 返回按时间倒序，回灌时反转成时间正序。
			for i := len(records) - 1; i >= 0; i-- {
				record := records[i]
				msg := platform.Message{
					ID:         record.MessageID,
					SenderID:   record.SenderID,
					SenderName: record.SenderName,
					Platform:   record.Platform,
					Content:    record.Content,
					Timestamp:  record.Timestamp,
				}
				messages = append(messages, &platform.ProcessedMessage{
					OriginalMessage: msg,
					Content:         record.Content,
					Timestamp:       record.Timestamp,
				})
			}
			if n := chatSession.RestoreLocalMessages(messages); n > 0 {
				logger.Sugar.Infow("[本地私聊] 从 storage 回灌上下文", "session_id", sessionID, "messages", n)
			}
		}
	}
	session := newPrivateChatSession(bot.config.LocalChat, chatSession, bot.runPrivateTurn)
	session.SetEventEmitter(webui.PublishLocalChatEvent)
	bot.privateChatSessions[sessionID] = session
	return session
}
