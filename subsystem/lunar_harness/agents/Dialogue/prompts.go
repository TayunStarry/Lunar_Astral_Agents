package Dialogue

// prompts.go 对话者系统提示词的组装（统一放在 LunarHarness/prompts）。

import (
	"regexp"
	"sort"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/prompts"
)

var friendsSectionRegex = regexp.MustCompile(`\n?\{friends-appearance\}\n?`)

// promptFile 月华的系统提示词文件名（与 prompts/ 下的文件同名）。
const promptFile = "lunarRole.md"

// RolePrompt 读取指定人格提示词，并注入三个人物样貌与朋友样貌。
//
// 月华与琉璃各读自己的人格文件，外观占位符由这里统一替换：琉璃的装配直接复用本函数，
// 保证 `{lunar-appearance}` 之类的占位符不会原样交给模型。
func RolePrompt(name string) string {
	raw, err := prompts.Read(name)
	if err != nil {
		logger.Error(LoggerModule, "读取"+Role+"提示词失败: %v", err)
		return "你的名字叫做月华, 是一个女孩子"
	}
	lunarAppearance, crystalAppearance := Painter.Appearances()
	prompt := strings.ReplaceAll(string(raw), "{lunar-appearance}", lunarAppearance)
	prompt = strings.ReplaceAll(prompt, "{crystal-appearance}", crystalAppearance)
	prompt = strings.ReplaceAll(prompt, "{yutong-appearance}", Painter.YutongAppearance())
	return applyFriendsAppearance(prompt)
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

// buildFriendsAppearanceSection 构建「朋友样貌」段落
func buildFriendsAppearanceSection() string {
	characters := Painter.CustomCharacters()
	names := make([]string, 0, len(characters))
	for name := range characters {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0)
	for _, name := range names {
		if name == "月华" || name == "琉璃" {
			continue
		}
		profile := characters[name]
		if strings.TrimSpace(profile.Appearance) == "" {
			continue
		}
		lines = append(lines, "- "+name+"："+profile.Look(false))
	}
	if len(lines) == 0 {
		return ""
	}
	return "## 朋友样貌\n\n" + strings.Join(lines, "\n") + "\n"
}

// applyFriendsAppearance 注入朋友样貌；无自定义角色时连标题一起移除
func applyFriendsAppearance(prompt string) string {
	section := buildFriendsAppearanceSection()
	if section == "" {
		return friendsSectionRegex.ReplaceAllString(prompt, "\n")
	}
	return strings.Replace(prompt, "{friends-appearance}", section, 1)
}
