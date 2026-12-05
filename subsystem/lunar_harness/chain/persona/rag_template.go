package persona

// rag_template.go RAG 记忆模板渲染（纯函数）。
//
// 发言者与全局两段渲染成用户侧上下文；应答者自己的发言不在这里渲染，
// 由调用方逐条还原成 assistant 消息，角色始终是助理。
// 条目顺序沿用召回结果（语义相关度降序），不再按时间重排。

import (
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// renderSpeakerRag 发言者专属记忆：昵称、评价与该发言者的相关记忆。
func renderSpeakerRag(speaker, attitude string, entries []memory.Entry) string {
	speaker = strings.TrimSpace(speaker)
	lines := []string{"## 发言者记忆"}
	if speaker != "" {
		lines = append(lines, "### 昵称: "+speaker)
	}
	if strings.TrimSpace(attitude) != "" {
		// 评价文案只来自 wishchain.AttitudeSentence 的固定映射，这里原样拼接。
		lines = append(lines, "- *月华的评价* ："+attitude)
	}
	lines = append(lines, ragEntryLines(entries, false)...)
	if len(lines) == 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// renderGlobalRag 全局共享额度记忆：带发言人前缀与时间。
func renderGlobalRag(entries []memory.Entry) string {
	lines := append([]string{"## 全局记忆"}, ragEntryLines(entries, true)...)
	if len(lines) == 1 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// ragEntryLines 记忆行的唯一渲染实现；保持传入顺序，不重新排序。
func ragEntryLines(entries []memory.Entry, withSpeaker bool) []string {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		content := strings.TrimSpace(entry.Content)
		if content == "" {
			continue
		}
		stamp := "时间未知"
		if entry.Timestamp > 0 {
			stamp = time.Unix(entry.Timestamp, 0).Format(ragTemplateTimeLayout)
		}
		speaker := ""
		if withSpeaker && isUserPartition(entry.Namespace) {
			speaker = "[" + strings.TrimSpace(entry.Namespace) + "]"
		}
		lines = append(lines, "- "+speaker+"["+stamp+"] "+content)
	}
	return lines
}

// isUserPartition 判断分区是否来自发言人目录（表情包与无归属不算）。
func isUserPartition(namespace string) bool {
	name := strings.TrimSpace(namespace)
	return name != "" && name != memory.EmojiPartition && name != memory.UnclassifiedPartition
}
