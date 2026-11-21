package processor

import (
	"strings"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/hook"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin"
)

func (bot *ChatBot) processCommands(processedMsg *platform.ProcessedMessage, message *platform.Message, session *chat.ChatSession) (bool, string, bool) {
	cmdContent := extractCommandContent(processedMsg.Content)
	logger.Sugar.Debugw("提取命令",
		"original", processedMsg.Content, "extracted", cmdContent)
	cmdMatch, found := bot.commandProcessor.FindCommand(cmdContent)
	if !found {
		return false, "", true
	}

	// 注入当前聊天上下文，让插件可以感知群聊与触发者
	cmdMatch.Platform = message.Platform
	cmdMatch.GroupID = message.GroupID
	cmdMatch.SenderID = message.SenderID

	logger.Sugar.Infow("检测到命令",
		"command", cmdMatch.CommandName, "original", cmdContent)

	if hookResult, err := hook.DefaultHookManager.Trigger(hook.HookChatCommandBeforeExecute, message, map[string]any{
		"command_name":   cmdMatch.CommandName,
		"plugin_id":      cmdMatch.PluginID,
		"matched_groups": cmdMatch.Groups,
	}); err != nil {
		logger.Sugar.Errorw("Hook chat.command.before_execute 触发失败", "error", err)
	} else if !hookResult.AllowContinue {
		logger.Sugar.Infow("命令被 Hook 中止", "command", cmdMatch.CommandName)
		return true, "", false
	}

	// 扩展模块命令（pluginID 以 "module:" 前缀，由扩展注册驱动）
	if strings.HasPrefix(cmdMatch.PluginID, extCommandPluginPrefix) {
		result, _ := bot.executeExtensionCommand(cmdMatch, processedMsg)
		logger.Sugar.Infow("扩展命令处理完成",
			"command", cmdMatch.CommandName, "group", cmdMatch.GroupID)
		return true, result, false
	}

	// 插件命令执行前设置 Session，让插件在 yara.send.text() 时能自动记入聊天历史
	if cmdMatch.PluginID != "" && session != nil {
		plugin.DefaultPluginManager.SetSessionForPlugin(cmdMatch.PluginID, session)
		defer plugin.DefaultPluginManager.ClearSessionForPlugin(cmdMatch.PluginID)
	}

	cmdResult, err := bot.commandProcessor.ExecuteCommand(cmdMatch)
	if err != nil {
		logger.Sugar.Errorw("命令执行失败", "error", err)
	}

	if _, err := hook.DefaultHookManager.Trigger(hook.HookChatCommandAfterExecute, message, map[string]any{
		"command_name":     cmdMatch.CommandName,
		"plugin_id":        cmdMatch.PluginID,
		"matched_groups":   cmdMatch.Groups,
		"success":          err == nil,
		"response":         cmdResult,
		"continue_process": false,
	}); err != nil {
		logger.Sugar.Errorw("Hook chat.command.after_execute 触发失败", "error", err)
	}

	return true, cmdResult, false
}

func extractCommandContent(fullContent string) string {
	if fullContent == "" {
		return ""
	}
	parts := strings.SplitN(fullContent, " : ", 2)
	if len(parts) >= 2 {
		cmdPart := strings.TrimSpace(parts[len(parts)-1])
		if cmdPart != "" {
			return cmdPart
		}
	}
	return fullContent
}
