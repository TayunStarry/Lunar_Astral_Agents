package Dialogue

// prompts.go 对话者系统提示词的组装（统一放在 LunarHarness/prompts）。
//
// 人物设定与外观统一由 engine/persona 人设库按格式注入提示词占位符，
// 这里不再维护任何角色外观或朋友样貌的拼接逻辑。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/prompts"
)

// promptFile 月华的系统提示词文件名（与 prompts/ 下的文件同名）。
const promptFile = "lunarRole.md"

// RolePrompt 读取指定人格提示词（设定类 / 外观类占位符已由 prompts.Read 经人设库展开）。
func RolePrompt(name string) string {
	raw, err := prompts.Read(name)
	if err != nil {
		logger.Error(LoggerModule, "读取"+Role+"提示词失败: %v", err)
		return "你的名字叫做月华, 是一个女孩子"
	}
	return string(raw)
}

// SystemPrompt 组装月华的系统提示词。
func SystemPrompt() string {
	return RolePrompt(promptFile)
}

// ReadAppendSettings 读取并规整追加设定。
func ReadAppendSettings() []string {
	settings := make([]string, 0, len(config.AgentAppendSettings))
	for _, line := range config.AgentAppendSettings {
		text := strings.TrimSpace(strings.ReplaceAll(line, "\r\n", "\n"))
		if text != "" {
			settings = append(settings, text)
		}
	}
	return settings
}