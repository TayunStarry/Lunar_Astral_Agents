package Painter

// prompts.go 绘制者提示词与统一人设库的对接。
//
// 角色设定、外观、服装与绘图中性预设全部由 engine/persona 统一管理，
// 绘制者这里只负责把立绘 / 合照参数交给人设库渲染。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/persona"
)

// systemPrompt 读取绘制者系统提示词（外观占位符已由 prompts.Read 经人设库展开）。
func systemPrompt() string {
	return readPrompt(rolePromptPath)
}

// renderTemplate 按 {key} 占位符填充模板。
func renderTemplate(template string, vars map[string]string) string {
	filled := template
	for key, value := range vars {
		filled = strings.ReplaceAll(filled, "{"+key+"}", value)
	}
	return tidyPrompt(filled)
}

func tidyPrompt(text string) string {
	text = regexpCommaComma.ReplaceAllString(text, "，")
	text = regexpCommaPeriod.ReplaceAllString(text, "。")
	text = regexpPeriodPeriod.ReplaceAllString(text, "。")
	text = regexpSpaceRun.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

// outfitText 返回人设默认服装（Q版优先使用 Q 版服装，缺失时回落全尺寸服装）。
func outfitText(profile persona.Persona, chibi bool) string {
	outfit := strings.TrimSpace(profile.OutfitFull)
	if chibi {
		if value := strings.TrimSpace(profile.OutfitChibi); value != "" {
			outfit = value
		}
	}
	if outfit == "" {
		return "穿着简洁得体的日常服装"
	}
	return outfit
}