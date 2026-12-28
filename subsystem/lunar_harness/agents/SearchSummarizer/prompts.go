package SearchSummarizer

// prompts.go 摘要提示词的加载与占位符渲染。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// loadPromptPair 读取任务型提示词，拆分为系统段与用户模板。
func loadPromptPair(name string) (string, string, error) {
	data, err := prompts.Read(name)
	if err != nil {
		logger.Error("CrystalAstral", "%s读取提示词 %s 失败: %v", modelRole, name, err)
		return "", "", err
	}
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return "", "", fmt.Errorf("提示词 %s 为空", name)
	}
	if index := strings.Index(raw, promptUserMarker); index >= 0 {
		system := strings.TrimSpace(raw[:index])
		user := strings.TrimSpace(raw[index+len(promptUserMarker):])
		return system, user, nil
	}
	return raw, "", nil
}

// renderPrompt 单次替换用户模板中的 {占位符}（避免正文内花括号被二次展开）。
func renderPrompt(template string, pairs ...string) string {
	return agentbase.RenderPrompt(template, pairs...)
}
