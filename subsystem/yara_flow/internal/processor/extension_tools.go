// 扩展模块接入：工具可见性过滤（白名单）、ToolDef 转换、命令动态注册与分派。
// 命令由扩展自己在注册时声明（name+pattern+tool），主程序不写死任何扩展命令。
package processor

import (
	"strings"
	"sync"

	"YaraFlow/internal/config"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// extCommandPluginPrefix 扩展命令在命令处理器中的 pluginID 前缀
const extCommandPluginPrefix = "module:"

// extCommandBinding 扩展命令绑定：命令命中后执行哪个扩展工具
type extCommandBinding struct {
	ModuleID string
	Tool     string
	ArgsKey  string // 把命名组的值作为工具主参数；空则用匹配到的分组名称原样传入 toolArgs
}

// 命令绑定的访问锁
var extCmdMu sync.Mutex

// extensionEntryAllowed 判断当前消息所在的群/用户在扩展工具白名单内
// 群聊匹配 AllowedGroups（平台:群号），私聊匹配 AllowedUsers（平台:用户ID）
func extensionEntryAllowed(info extension.ExtensionToolInfo, platformName, groupID, senderID string) bool {
	// 本地聊天默认宽松：未显式限制即可用；只有“只声明群白名单、没有用户白名单”的扩展排除。
	if groupID == "" && strings.EqualFold(platformName, "local") {
		return !(len(info.AllowedGroups) > 0 && len(info.AllowedUsers) == 0)
	}
	if groupID != "" {
		for _, g := range info.AllowedGroups {
			if matchWhitelistEntry(g, platformName, groupID) {
				return true
			}
		}
		return false
	}
	for _, u := range info.AllowedUsers {
		if matchWhitelistEntry(u, platformName, senderID) {
			return true
		}
	}
	return false
}

// matchWhitelistEntry 白名单条目匹配："平台:ID" 或纯 ID
func matchWhitelistEntry(entry, platformName, id string) bool {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return false
	}
	if strings.Contains(entry, ":") {
		return entry == platformName+":"+id
	}
	return entry == id
}

// extensionToolToDefData 将扩展工具定义转换为决策链使用的 ToolDefData
func extensionToolToDefData(info extension.ExtensionToolInfo) config.ToolDefData {
	td := config.ToolDefData{
		Name:        info.Tool.Name,
		Description: info.Tool.Description,
		Visibility:  info.Tool.Visibility,
		ToolType:    info.Tool.ToolType,
		Group:       info.Tool.Group,
		Guide:       info.Tool.Guide,
	}
	for _, p := range info.Tool.Parameters {
		td.Parameters = append(td.Parameters, config.ToolParamData{
			Name:        p.Name,
			Type:        p.Type,
			Description: p.Description,
			Required:    p.Required,
		})
	}
	return td
}

// SyncExtensionCommands 由扩展注册/离线驱动：动态注册或注销扩展声明的命令。
func (bot *ChatBot) SyncExtensionCommands(moduleID string, online bool, commands []extension.CommandDef) {
	if online {
		// 核心绑定的注册表记录（先清掉该模块旧命令，处理重注册/重连）
		bot.unregisterModuleCommands(moduleID)

		cmdMap := map[string]extCommandBinding{}
		for _, c := range commands {
			if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Pattern) == "" {
				continue
			}
			err := bot.commandProcessor.RegisterCommand(c.Name, c.Pattern, extCommandPluginPrefix+moduleID)
			if err != nil {
				logger.Sugar.Errorw("[Extension][命令] 注册命令失败",
					"module", moduleID, "cmd", c.Name, "error", err)
				continue
			}
			cmdMap[c.Name] = extCommandBinding{ModuleID: moduleID, Tool: c.Tool, ArgsKey: c.ArgsKey}
			logger.Sugar.Infow("[Extension][命令] 注册命令", "module", moduleID, "cmd", c.Name)
		}
		bot.setExtensionCommandBindings(cmdMap)

	} else {
		bot.unregisterModuleCommands(moduleID)
		logger.Sugar.Infow("[Extension][命令] 模块离线，注销其命令", "module", moduleID)
	}
}

// unregisterModuleCommands 按模块注销其此前注册的所有命令
func (bot *ChatBot) unregisterModuleCommands(moduleID string) {
	var toRemove []string
	bot.withExtensionCommandBindings(func(m map[string]extCommandBinding) {
		for name, b := range m {
			if b.ModuleID == moduleID {
				toRemove = append(toRemove, name)
			}
		}
	})
	for _, name := range toRemove {
		bot.commandProcessor.UnregisterCommand(name)
	}
}

func (bot *ChatBot) setExtensionCommandBindings(m map[string]extCommandBinding) {
	if bot == nil {
		return
	}
	extCmdMu.Lock()
	defer extCmdMu.Unlock()
	for k, v := range m {
		bot.extCommandBindings[k] = v
	}
}

func (bot *ChatBot) withExtensionCommandBindings(fn func(map[string]extCommandBinding)) {
	if bot == nil {
		return
	}
	extCmdMu.Lock()
	defer extCmdMu.Unlock()
	fn(bot.extCommandBindings)
}

// executeExtensionCommand 执行扩展命令：根据绑定查对应扩展模块并执行其工具。
// 白名单校验复用工具执行器（extensionModuleAllowed）。
func (bot *ChatBot) executeExtensionCommand(cmdMatch *CommandMatch, processedMsg *platform.ProcessedMessage) (string, bool) {
	var binding extCommandBinding
	bot.withExtensionCommandBindings(func(m map[string]extCommandBinding) {
		binding = m[cmdMatch.CommandName]
	})
	if binding.ModuleID == "" || bot.toolExecutor == nil {
		return "", false
	}

	// 构造工具参数：取命名组。ArgsKey 非空时主参数取该组值；否则把命名组原样放入 toolArgs
	toolArgs := map[string]any{}
	if binding.ArgsKey != "" {
		toolArgs[binding.ArgsKey] = cmdMatch.Groups[binding.ArgsKey]
	} else {
		for k, v := range cmdMatch.Groups {
			toolArgs[k] = v
		}
	}

	results, err := bot.toolExecutor.ExecuteExtensionToolByName(binding.Tool, toolArgs, processedMsg)
	if err != nil {
		logger.Sugar.Warnw("[Extension][命令] 扩展命令执行失败",
			"cmd", cmdMatch.CommandName, "module", binding.ModuleID, "error", err)
		return "命令执行失败: " + err.Error(), true
	}
	if len(results) == 0 {
		return "命令未返回结果", true
	}
	if !results[0].Success {
		return "命令执行失败: " + results[0].Error, true
	}
	return results[0].Result, true
}
