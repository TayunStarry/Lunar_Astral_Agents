package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"YaraFlow/internal/computeruse"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

// ExtensionToolProvider 扩展模块工具提供方（由 ToolExecutor 依赖，实际为 extension.Manager）
type ExtensionToolProvider interface {
	FindModuleByToolName(toolName string) *extension.ModuleInfo
}

// toolRunRequest 转发给扩展进程的单次工具调用请求
type toolRunRequest struct {
	ToolName  string                 `json:"tool_name"`
	Args      map[string]any `json:"args"`
	GroupID   string                 `json:"group_id"`
	SessionID string                 `json:"session_id"`
	UserID    string                 `json:"user_id"`
	Platform  string                 `json:"platform"`
}

// toolRunResponse 扩展进程单次工具调用结果
type toolRunResponse struct {
	Success bool   `json:"success"`
	Result  string `json:"result"`
	Error   string `json:"error"`
}

// ExecuteExtensionToolByName 执行扩展模块的单个细粒度工具（同步阻塞，等待结果）。
// 供主智能体原生 Function Calling 决策链逐条调用；内部完成白名单校验、并发闩、HTTP 调用与超时控制。
func (te *ToolExecutor) ExecuteExtensionToolByName(toolName string, toolArgs map[string]any, processedMsg *platform.ProcessedMessage) ([]types.ToolResult, error) {
	if te.extToolProvider == nil {
		return nil, fmt.Errorf("扩展模块工具未接入")
	}
	mod := te.extToolProvider.FindModuleByToolName(toolName)
	if mod == nil {
		return nil, fmt.Errorf("扩展工具未注册或模块离线: %s", toolName)
	}

	// 会话/用户上下文：优先从"本次调用携带的消息"构建（每条消息一份，天然不会串群）；
	// 只有拿不到消息（命令/门控等旧入口）时才退回决策链注入的共享上下文。
	msgCtx := te.buildToolContextForMsg(processedMsg)
	platformName, _ := msgCtx["platform"].(string)
	groupID, _ := msgCtx["groupId"].(string)
	userID, _ := msgCtx["userId"].(string)
	sessionID, _ := msgCtx["sessionId"].(string)
	if sessionID == "" {
		if ctx := te.builtinToolCtxSnapshot(); ctx != nil {
			platformName, groupID, userID, sessionID = ctx.Platform, ctx.GroupID, ctx.UserID, ctx.SessionID
		}
	}
	if sessionID == "" {
		return nil, fmt.Errorf("缺少当前消息会话上下文")
	}

	// 白名单校验（扩展配置是唯一权威，主程序按其上报的策略过滤）
	if !extensionModuleAllowed(mod, platformName, groupID, userID) {
		return nil, fmt.Errorf("当前群/用户不在「%s」的授权白名单内", mod.Name)
	}

	// 并发闩：避免多会话/多用户并发打同一台物理机造成键鼠冲突；单次调用时长短，不互相卡
	if !computeruse.TryAcquire(groupID, sessionID, mod.ID, mod.Port, userID, toolName) {
		return nil, fmt.Errorf("电脑操作正在执行另一操作，请稍后再试")
	}
	defer computeruse.Release(groupID)

	req := toolRunRequest{
		ToolName:  toolName,
		Args:      toolArgs,
		GroupID:   groupID,
		SessionID: sessionID,
		UserID:    userID,
		Platform:  platformName,
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	// 单次工具调用超时（最长到 shell_exec/wait 上限）+ 余量；扩展进程与主程序回调均在 localhost
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Post(
		fmt.Sprintf("http://127.0.0.1:%d/api/tools/run", mod.Port),
		"application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("调用电脑操作扩展失败: %w", err)
	}
	defer resp.Body.Close()

	var runResp toolRunResponse
	if err := json.NewDecoder(resp.Body).Decode(&runResp); err != nil {
		return nil, fmt.Errorf("解析电脑操作结果失败: %w", err)
	}
	if !runResp.Success {
		return nil, fmt.Errorf("电脑操作被拒绝: %s", runResp.Error)
	}

	logger.Sugar.Infow("电脑操作工具调用完成",
		"tool", toolName, "group_id", groupID, "user_id", userID)

	return []types.ToolResult{{
		Success:  true,
		Status:   types.ToolStatusDone,
		ToolName: toolName,
		Result:   runResp.Result,
	}}, nil
}

// extensionModuleAllowed 判断当前消息所在的群/用户在扩展白名单内
// 群聊匹配 allowed_groups（平台:群号），私聊匹配 allowed_users（平台:用户ID）
func extensionModuleAllowed(mod *extension.ModuleInfo, platformName, groupID, userID string) bool {
	// 本地聊天默认宽松：未显式限制即可用；只有“只声明群白名单、没有用户白名单”的扩展排除。
	if groupID == "" && strings.EqualFold(platformName, "local") {
		return !(len(mod.AllowedGroups) > 0 && len(mod.AllowedUsers) == 0)
	}
	if groupID != "" {
		for _, g := range mod.AllowedGroups {
			if matchPolicyEntry(g, platformName, groupID) {
				return true
			}
		}
		return false
	}
	for _, u := range mod.AllowedUsers {
		if matchPolicyEntry(u, platformName, userID) {
			return true
		}
	}
	return false
}

// matchPolicyEntry 白名单条目匹配："平台:ID" 或纯 ID
func matchPolicyEntry(entry, platformName, id string) bool {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return false
	}
	if strings.Contains(entry, ":") {
		return entry == platformName+":"+id
	}
	return entry == id
}
