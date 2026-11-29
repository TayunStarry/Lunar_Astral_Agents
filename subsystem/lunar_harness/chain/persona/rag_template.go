package persona

// rag_template.go RAG 记忆模板渲染（纯函数）。
//
// 排版顺序固定：`## 聊天对象` → `## 远期记忆`。
// `## 近期记忆` 不再是本模板里的标题：近期记忆就是紧随其后的真实聊天记录，
// 历史排在系统提示词之后、本段之前，标题落在段尾只会变成一个没有内容的空标题。
// 不读库、不调模型、不改任何状态；检索结果与评价文案全部由调用方给出。

import (
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// renderRagTemplate 按规格渲染记忆段。
//
// 空态规则：
//   - 昵称块除评价外没有记忆时，只保留标题 + 评价 bullet；
//   - 评价也没有时整块不出现；
//   - 所有昵称块都不出现时省略 `## 聊天对象`；
//   - 远期无条目时连标题一起省略；两块都没有时返回空串（整条消息不出现）。
func renderRagTemplate(result memory.CompletionResult, attitudes map[string]string) string {
	var builder strings.Builder
	if blocks := ragNicknameBlocks(result.PerUser, attitudes); len(blocks) > 0 {
		builder.WriteString("## 聊天对象\n\n")
		for index, block := range blocks {
			if index > 0 {
				builder.WriteString("\n")
			}
			builder.WriteString(block)
			builder.WriteString("\n")
		}
		builder.WriteString("\n")
	}
	if lines := ragGlobalLines(result.Global); len(lines) > 0 {
		builder.WriteString("## 远期记忆\n")
		builder.WriteString(strings.Join(lines, "\n"))
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}

// ragNicknameBlocks 生成昵称块；没有任何可渲染内容的块直接跳过。
//
// 聊天对象先按检索结果顺序排列；只有评价、没有记忆的参与者补在末尾（按用户名排序），
// 这样「仅评价」的昵称块也能按空态规则呈现。
func ragNicknameBlocks(perUser []memory.UserMemories, attitudes map[string]string) []string {
	entriesByUser := make(map[string][]memory.Entry, len(perUser))
	order := make([]string, 0, len(perUser))
	for _, item := range perUser {
		user := strings.TrimSpace(item.UserName)
		if user == "" {
			continue
		}
		if _, ok := entriesByUser[user]; !ok {
			order = append(order, user)
		}
		entriesByUser[user] = item.Entries
	}
	attitudeOnly := make([]string, 0)
	for user := range attitudes {
		if _, ok := entriesByUser[user]; !ok {
			attitudeOnly = append(attitudeOnly, user)
		}
	}
	sort.Strings(attitudeOnly)
	order = append(order, attitudeOnly...)

	blocks := make([]string, 0, len(order))
	for _, user := range order {
		lines := []string{"### 昵称: " + user}
		if attitude, ok := attitudes[user]; ok && attitude != "" {
			// 评价文案只来自 wishchain.AttitudeSentence 的固定映射，这里原样拼接。
			lines = append(lines, "- *月华的评价* ："+attitude)
		}
		lines = append(lines, ragMemoryLines(entriesByUser[user], memory.PerUserLimit)...)
		// 只有标题：既没有评价也没有记忆，整块不出现。
		if len(lines) == 1 {
			continue
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return blocks
}

// ragMemoryLines 生成记忆 bullet：按时间升序，limit<=0 表示不额外截断。
// 昵称块内的行不带发言人：用户名已由 `### 昵称` 标题给出。
func ragMemoryLines(entries []memory.Entry, limit int) []string {
	return ragEntryLines(entries, limit, false)
}

// ragGlobalLines 远期记忆行：用户名目录来源带发言人前缀 `[用户名][时间] 正文`；
// 无归属与其它非用户目录来源仍为 `[时间] 正文`。
func ragGlobalLines(entries []memory.Entry) []string {
	return ragEntryLines(entries, 0, true)
}

// ragEntryLines 记忆行的唯一渲染实现。
func ragEntryLines(entries []memory.Entry, limit int, withSpeaker bool) []string {
	candidates := make([]memory.Entry, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Content) == "" {
			continue
		}
		candidates = append(candidates, entry)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		aUnknown := candidates[i].Timestamp <= 0
		bUnknown := candidates[j].Timestamp <= 0
		if aUnknown != bUnknown {
			return !aUnknown
		}
		if candidates[i].Timestamp != candidates[j].Timestamp {
			return candidates[i].Timestamp < candidates[j].Timestamp
		}
		return candidates[i].ID < candidates[j].ID
	})
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}
	lines := make([]string, 0, len(candidates))
	for _, entry := range candidates {
		stamp := "时间未知"
		if entry.Timestamp > 0 {
			stamp = time.Unix(entry.Timestamp, 0).Format(ragTemplateTimeLayout)
		}
		speaker := ""
		if withSpeaker && isUserPartition(entry.Namespace) {
			speaker = "[" + strings.TrimSpace(entry.Namespace) + "]"
		}
		lines = append(lines, "- "+speaker+"["+stamp+"] "+strings.TrimSpace(entry.Content))
	}
	return lines
}

// isUserPartition 判断分区是否来自用户名目录（表情包与无归属都不算）。
func isUserPartition(namespace string) bool {
	name := strings.TrimSpace(namespace)
	return name != "" && name != memory.EmojiPartition && name != memory.UnclassifiedPartition
}
