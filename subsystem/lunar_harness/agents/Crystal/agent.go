package Crystal

// agent.go 琉璃人格的系统提示词与发言前缀。
//
// 琉璃与月华共用同一份对话实现，但在标识上是两个智能体（crystal / dialogue）：
// 各自持有自己的系统提示词、工具清单、心情、发言前缀、TTS 音色与引擎 KV 上下文快照；
// 近期历史、远期记忆（RAG）、愿望与当前时间共用同一份。人格差异只在提示词取材与
// 说话人前缀，模型调用、上下文组装与轮次编排一律由 chain/persona + protocol/agentbase 承担。

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// SystemPrompt 琉璃人格的系统提示词（人格差异只在这里取材）。
//
// 提示词装配与月华共用同一份实现：外观占位符在这里被替换，不会原样交给模型。
func SystemPrompt() string {
	raw := strings.TrimSpace(Dialogue.RolePrompt(promptFile))
	if raw == "" {
		raw = "你是琉璃，负责文件编辑与故事创作、配置调控、桌面操作与 LTPX 扩展应用，也可书写共享日记。只能通过工具操作，不要臆造结果。"
	}
	return raw
}

// WithSpeakerPrefix 给琉璃的发言补统一说话人前缀 `[用户: 琉璃]: `。
//
// 愿望到期提醒等以琉璃名义进入未读队列的消息共用本函数，保证前缀只有一份实现。
func WithSpeakerPrefix(text string) string {
	return memory.WithSpeakerPrefix(SpeakerName, text)
}
