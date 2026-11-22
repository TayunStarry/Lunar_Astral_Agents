package thinking

// runtime_message.go 对话者运行时消息：全局共享的时间/心情/刚做过的事与愿望清单。

import (
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/prompts"
)

func currentGlobalMessage() RuntimeGlobalMessage {
	moodSnapshot := wishchain.SnapshotMood()
	return RuntimeGlobalMessage{
		Timestamp: time.Now().Unix(),
		MoodLabel: moodSnapshot.Label,
	}
}

// buildRuntimeGlobalMessage 按 Markdown 分节渲染运行时消息。
//
// 状态固定为「现在的时间 / 月华的心情」，活动按事件类型分条列出：
// 只有当天真正执行过的事件类型才出现，没执行的类型不占位、不显示。
// 愿望清单节沿用 wishchain.FormatList 的文案，执念存在时作为独立一节追加。
func buildRuntimeGlobalMessage() PostMessage {
	message := currentGlobalMessage()
	var builder strings.Builder
	builder.WriteString(prompts.RuntimeStatus())
	builder.WriteString("\n")
	builder.WriteString("- 月华的心情: ")
	builder.WriteString(emptyAsText(message.MoodLabel, "开心"))
	builder.WriteString("\n")
	if entries := activity.Entries(); len(entries) > 0 {
		builder.WriteString("\n## 刚才在做什么\n")
		for _, entry := range entries {
			builder.WriteString("- ")
			builder.WriteString(entry.Label)
			builder.WriteString("：")
			builder.WriteString(entry.Text)
			builder.WriteString("\n")
		}
	}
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
