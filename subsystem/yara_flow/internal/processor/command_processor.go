package processor

import (
	"regexp"
	"strings"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
)

type CommandMatch struct {
	CommandName string
	PluginID    string
	MatchedText string
	Groups      map[string]string
	Platform    string // 触发命令的平台（如 qq, telegram）
	GroupID     string // 触发命令的群组ID
	SenderID    string // 触发命令的用户ID（供插件做权限校验）
}

type CommandProcessor struct {
	config           *config.Config
	commands         []CommandDefinition
	onExecuteCommand func(cmdMatch *CommandMatch) (string, error)
}

type CommandDefinition struct {
	Name     string
	Pattern  string
	PluginID string
	Regex    *regexp.Regexp
}

func NewCommandProcessor(cfg *config.Config) *CommandProcessor {
	cp := &CommandProcessor{
		config:   cfg,
		commands: make([]CommandDefinition, 0),
	}
	return cp
}

func (cp *CommandProcessor) FindCommand(text string) (*CommandMatch, bool) {
	text = strings.TrimSpace(text)
	// 去除开头可能存在的不可见Unicode字符（BOM、零宽空格等）
	text = strings.TrimLeftFunc(text, func(r rune) bool {
		switch r {
		case '\uFEFF', // BOM
			'\u200B',                                                                                                                                                       // 零宽空格
			'\u200C',                                                                                                                                                       // 零宽非连接符
			'\u200D',                                                                                                                                                       // 零宽连接符
			'\u200E',                                                                                                                                                       // 左至右标记
			'\u200F',                                                                                                                                                       // 右至左标记
			'\u2060',                                                                                                                                                       // 词连接符
			'\uFE00', '\uFE01', '\uFE02', '\uFE03', '\uFE04', '\uFE05', '\uFE06', '\uFE07', '\uFE08', '\uFE09', '\uFE0A', '\uFE0B', '\uFE0C', '\uFE0D', '\uFE0E', '\uFE0F', // 变体选择符
			'\u2061', '\u2062', '\u2063', '\u2064': // 不可见运算符
			return true
		default:
			return false
		}
	})

	for _, cmd := range cp.commands {
		if cmd.Regex.MatchString(text) {
			match := cmd.Regex.FindStringSubmatch(text)
			groups := make(map[string]string)

			// 完整匹配（match[0]）固定放 "0" 组，供 ExecuteCommand 还原命令文本：
			// LTP9 插件按其注册正则匹配命令原文，CommandName 是带插件前缀的镜像 key，
			// 不可作为匹配文本，必须回退到命中的原始内容。
			if len(match) > 0 {
				groups["0"] = match[0]
			}

			for i, name := range cmd.Regex.SubexpNames() {
				if i > 0 && i < len(match) && name != "" {
					groups[name] = match[i]
				}
			}

			if len(groups) <= 1 && len(match) > 1 {
				for i := 1; i < len(match); i++ {
					groups[string(rune('0'+i))] = match[i]
				}
			}

			return &CommandMatch{
				CommandName: cmd.Name,
				PluginID:    cmd.PluginID,
				MatchedText: text,
				Groups:      groups,
			}, true
		}
	}

	return nil, false
}

func (cp *CommandProcessor) ExecuteCommand(cmdMatch *CommandMatch) (string, error) {
	logger.Info("Executing command: " + cmdMatch.CommandName)
	if cp.onExecuteCommand != nil {
		return cp.onExecuteCommand(cmdMatch)
	}
	return "", nil
}

func (cp *CommandProcessor) RegisterCommand(name, pattern, pluginID string) error {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return err
	}

	cp.commands = append(cp.commands, CommandDefinition{
		Name:     name,
		Pattern:  pattern,
		PluginID: pluginID,
		Regex:    re,
	})

	return nil
}

func (cp *CommandProcessor) UnregisterCommand(name string) {
	for i, cmd := range cp.commands {
		if cmd.Name == name {
			cp.commands = append(cp.commands[:i], cp.commands[i+1:]...)
			return
		}
	}
}

func (cp *CommandProcessor) GetCommands() []CommandDefinition {
	return cp.commands
}

func (cp *CommandProcessor) SetOnExecuteCommand(fn func(cmdMatch *CommandMatch) (string, error)) {
	cp.onExecuteCommand = fn
}
