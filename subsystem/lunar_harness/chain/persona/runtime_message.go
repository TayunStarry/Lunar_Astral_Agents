package persona

// runtime_message.go 对话者运行时消息：全局共享的时间/愿望清单与当前人格的心情。

import (
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/prompts"
)

func currentGlobalMessage(persona string) RuntimeGlobalMessage {
	moodSnapshot := wishchain.SnapshotMood(persona)
	return RuntimeGlobalMessage{
		Timestamp: time.Now().Unix(),
		MoodLabel: moodSnapshot.Label,
	}
}

// buildRuntimeGlobalMessage 按 Markdown 分节渲染运行时消息。
//
// 状态固定为「现在的时间 / 当前人格的心情」，随后是共享的愿望清单与执念：
// 心情是人格属性，人格按本轮路由取；愿望清单两人格共用同一份。
// 「最近在做的事」这一类活动字段已从运行时消息中移除：生活不再自动执行业务动作，
// 做过什么由共享记忆按需召回，不再常驻上下文。
func buildRuntimeGlobalMessage(persona string) PostMessage {
	message := currentGlobalMessage(persona)
	var builder strings.Builder
	builder.WriteString(prompts.RuntimeStatus())
	builder.WriteString("\n")
	builder.WriteString("- ")
	builder.WriteString(personaSpeaker(persona))
	builder.WriteString("的心情: ")
	builder.WriteString(emptyAsText(message.MoodLabel, "开心"))
	builder.WriteString("\n")
	builder.WriteString("\n## 愿望清单\n")
	builder.WriteString(wishListSection())
	if obsession := obsessionText(); obsession != "" {
		builder.WriteString("\n\n## 执念\n")
		builder.WriteString(obsession)
	}
	return PostMessage{Role: RoleUser, Content: builder.String()}
}

func emptyAsText(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
