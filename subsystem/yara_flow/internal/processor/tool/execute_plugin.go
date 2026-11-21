package tool

import (
	"fmt"
	"strings"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/tongshadow"
)

// executePluginToolByName 按指定工具名执行插件工具（同步）
func (te *ToolExecutor) executePluginToolByName(toolName string, toolArgs map[string]any, processedMsg *platform.ProcessedMessage) ([]types.ToolResult, error) {
	pluginID, err := te.pluginExecutor.FindPluginByToolName(toolName)
	if err != nil {
		return nil, err
	}

	// 构建插件工具上下文快照（groupId, messageId, userId, platform, image_urls 等）
	toolContext := te.buildToolContextForMsg(processedMsg)
	if err := te.checkPluginAuthorized(pluginID, toolContext); err != nil {
		return nil, err
	}

	// 为该插件缓存当前会话，使工具内 engine.send 也能走统一发送记录（[发出]日志+聊天历史）
	if sid, _ := toolContext["sessionId"].(string); sid != "" {
		if session, ok := chat.DefaultChatManager.GetSession(sid); ok {
			te.pluginExecutor.SetSessionForPlugin(pluginID, session)
		}
	}

	result, err := te.pluginExecutor.ExecuteTool(pluginID, toolName, toolArgs, toolContext)
	if err != nil {
		return nil, err
	}
	resultStr := fmt.Sprintf("%v", result)
	return []types.ToolResult{{
		Success:  true,
		Status:   types.ToolStatusDone,
		ToolName: toolName,
		Result:   resultStr,
	}}, nil
}

// checkPluginAuthorized 执行前复核插件授权。
// 工具表的可见性过滤只决定模型"看不看得见"，模型仍可能直接按名字调用；
// 执行入口才是真正的边界，没授权就在这里挡掉。
func (te *ToolExecutor) checkPluginAuthorized(pluginID string, toolContext map[string]any) error {
	if te.pluginExecutor == nil {
		return nil
	}
	plat, _ := toolContext["platform"].(string)
	groupID, _ := toolContext["groupId"].(string)
	if !te.pluginExecutor.IsPluginAuthorizedForContext(pluginID, plat, groupID) {
		return fmt.Errorf("插件 %s 未授权在当前会话使用", pluginID)
	}
	return nil
}

// buildToolContextForMsg 从当前消息构建插件工具上下文字典。
// 关键会话字段（sessionId/groupId/platform/userId 等）直接从消息本身获取，
// 避免跨群并发时读到共享 builtinToolCtx 被其他群覆盖的错误上下文（发错群问题）。
// 会话专属数据（短ID映射、图片列表）从会话管理器按正确 sessionId 重新读取。
func (te *ToolExecutor) buildToolContextForMsg(msg *platform.ProcessedMessage) map[string]any {
	if msg == nil {
		return map[string]any{}
	}
	om := msg.OriginalMessage
	// 会话 id 唯一来源：群聊哈希 / 私聊 local:<uid>。
	// 私聊若沿用 CalculateSessionID 会拿到 lunar|uid|date，插件上下文、
	// 图片、异步回调都会落到不存在的会话。
	sessionID := chat.SessionIDForMessage(&om)
	ctx := map[string]any{
		"sessionId":        sessionID,
		"platform":         om.Platform,
		"groupId":          om.GroupID,
		"userId":           om.SenderID,
		"senderName":       om.SenderName,
		"messageId":        om.ID,
		"replyMessageId":   om.ReplyMessageID,
		"messageIDMapping": map[string]string{},
		"image_urls":       []string{},
		"isGroup":          om.GroupID != "",
	}

	// 会话专属数据（短ID映射、图片列表）从会话管理器读取，保证与会话一致
	if sessionID, ok := ctx["sessionId"].(string); ok && sessionID != "" {
		if session, ok := chat.DefaultChatManager.GetSession(sessionID); ok {
			if mapping := session.GetMessageIDMapping(); mapping != nil {
				ctx["messageIDMapping"] = mapping
			}
			if urls := session.GetGlobalImageURLs(); urls != nil && len(urls) > 0 {
				ctx["image_urls"] = urls
			}
			// 兜底：会话上下文已压缩导致 [图片N] 序号拿不到 URL 时，
			// 从持久化缓存（vision_image_ref）按最近使用回补，供插件 getCached 复用仍存在的参考图
			if len(ctx["image_urls"].([]string)) == 0 {
				if cached := GetRecentCachedImageURLs(10); len(cached) > 0 {
					ctx["image_urls"] = cached
				}
			}
			// 图片描述取自聊天记录 [图片N：描述]，供插件直接使用，避免重新识别
			if descs := session.GetGlobalImageDescriptions(); descs != nil {
				ctx["image_descriptions"] = descs
			}
		}
	}
	// 瞳影自画像外貌描述：插件画自己时直接复用，不必每次重新识图
	if tongshadow.DefaultManager != nil {
		if desc := strings.TrimSpace(tongshadow.DefaultManager.GetSelfDescription()); desc != "" {
			ctx["self_description"] = desc
		}
	}
	return ctx
}

// isAsyncToolBusy 判断 (工具名, 会话) 是否已有异步任务在执行
func (te *ToolExecutor) isAsyncToolBusy(key string) bool {
	te.asyncInflightMu.Lock()
	defer te.asyncInflightMu.Unlock()
	return te.asyncInflight[key]
}

// markAsyncToolBusy 标记 (工具名, 会话) 的异步任务开始执行
func (te *ToolExecutor) markAsyncToolBusy(key string) {
	te.asyncInflightMu.Lock()
	defer te.asyncInflightMu.Unlock()
	te.asyncInflight[key] = true
}

// clearAsyncToolBusy 清除 (工具名, 会话) 的异步任务执行标记
func (te *ToolExecutor) clearAsyncToolBusy(key string) {
	te.asyncInflightMu.Lock()
	defer te.asyncInflightMu.Unlock()
	delete(te.asyncInflight, key)
}

// launchAsyncPluginTool 异步执行插件工具。
// 调用后立即返回（不阻塞主消息循环），耗时工作在后台 goroutine 执行，
// 完成后通过 asyncNotifyFn 通知 Planner（若已设置）。
// 注意：必须在此处基于当前消息快照上下文，避免 goroutine 运行时
// builtinToolCtx 已被后续其他群的消息覆盖（发错群问题）。
// 同会话同异步工具单实例限制：前一个尚未完成时，后续请求直接丢弃（返回 false）。
func (te *ToolExecutor) launchAsyncPluginTool(toolName string, toolArgs map[string]any, processedMsg *platform.ProcessedMessage) (bool, string) {
	// 基于当前消息快照上下文，防止 goroutine 延迟执行时上下文被其他消息覆盖
	ctxSnapshot := te.buildToolContextForMsg(processedMsg)
	sessionID, _ := ctxSnapshot["sessionId"].(string)

	// 单实例限制：同会话前一个异步任务仍在执行时，丢弃本次请求（不排队、不启动）
	busyKey := toolName + "\x00" + sessionID
	if te.isAsyncToolBusy(busyKey) {
		return false, "上一个任务还在生成中，本次请求已忽略，请等它完成后再试"
	}
	te.markAsyncToolBusy(busyKey)

	go func() {
		defer func() {
			te.clearAsyncToolBusy(busyKey)
			if rec := recover(); rec != nil {
				logger.Sugar.Warnw("异步插件工具 panic", "tool", toolName, "panic", rec)
			}
		}()

		// 使用快照上下文执行，而非 goroutine 运行时再读 te.builtinToolCtx
		results, err := te.executePluginToolByNameWithContext(toolName, toolArgs, ctxSnapshot)
		if te.asyncNotifyFn == nil {
			logger.Sugar.Infow("异步插件工具执行完成（未设置通知回调）", "tool", toolName, "err", err)
			return
		}
		if err != nil {
			te.asyncNotifyFn(sessionID, fmt.Sprintf("工具 %s 执行失败：%v", toolName, err))
			return
		}
		summary := ""
		if len(results) > 0 {
			summary = results[0].Result
		}
		te.asyncNotifyFn(sessionID, fmt.Sprintf("工具 %s 执行完成：%s", toolName, summary))
	}()
	return true, ""
}

// executePluginToolByNameWithContext 使用指定上下文快照执行插件工具，避免异步竞态。
func (te *ToolExecutor) executePluginToolByNameWithContext(toolName string, toolArgs map[string]any, toolContext map[string]any) ([]types.ToolResult, error) {
	pluginID, err := te.pluginExecutor.FindPluginByToolName(toolName)
	if err != nil {
		return nil, err
	}
	if err := te.checkPluginAuthorized(pluginID, toolContext); err != nil {
		return nil, err
	}

	result, err := te.pluginExecutor.ExecuteTool(pluginID, toolName, toolArgs, toolContext)
	if err != nil {
		return nil, err
	}
	resultStr := fmt.Sprintf("%v", result)
	return []types.ToolResult{{
		Success:  true,
		Status:   types.ToolStatusDone,
		ToolName: toolName,
		Result:   resultStr,
	}}, nil
}
