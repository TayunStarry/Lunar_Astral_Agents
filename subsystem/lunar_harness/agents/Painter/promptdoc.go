package Painter

// promptdoc.go 读取内嵌提示词。

import (
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/prompts"
)

// readPrompt 读取内嵌提示词（失败返回空串）。
func readPrompt(name string) string {
	raw, err := prompts.Read(name)
	if err != nil {
		logger.Error(module, "读取提示词 %s 失败: %v", name, err)
		return ""
	}
	return string(raw)
}