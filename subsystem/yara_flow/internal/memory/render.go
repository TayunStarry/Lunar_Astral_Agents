package memory

import (
	"context"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/storage"
)

// RenderLines 把召回条目渲染成模型可读文本。
// 事实：「人名：内容」；情景：「- [来源群 · 时间] 摘要」。
// 名字/群名只是展示层补充，取不到时退回原始 id，不影响召回结果。
func (m *Memory) RenderLines(ctx context.Context, items []RecallItem) (string, error) {
	if len(items) == 0 {
		return "", nil
	}

	ids := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if it.PersonID == "" || seen[it.PersonID] {
			continue
		}
		seen[it.PersonID] = true
		ids = append(ids, it.PersonID)
	}
	names, err := m.DisplayNames(ctx, ids)
	if err != nil {
		return "", err
	}

	groupNames := make(map[string]string)
	var sb strings.Builder
	for _, it := range items {
		line := renderItem(it, names, groupNames)
		if line == "" {
			continue
		}
		sb.WriteString(line)
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n"), nil
}

// displayFactKey 去掉旧记忆塔留下的技术前缀和占位括号，只影响展示。
func displayFactKey(key string) string {
	k := strings.TrimSpace(key)
	if isStatementKey(k) {
		return ""
	}
	if isRelationKey(k) {
		return "关系"
	}
	for _, p := range []string{
		"stable_facts.", "stable_facts_", "recent.", "recent_",
		"relationship.", "relationship_", "identity.", "identity_",
		"身份_", "稳定了解_",
	} {
		k = strings.TrimPrefix(k, p)
	}
	k = strings.ReplaceAll(k, "{", "")
	k = strings.ReplaceAll(k, "}", "")
	k = strings.ReplaceAll(k, ":", "：")
	if strings.TrimSpace(k) == "" {
		return key
	}
	return k
}

func renderItem(it RecallItem, names, groupNames map[string]string) string {
	switch it.Kind {
	case KindFact:
		name := names[it.PersonID]
		if name == "" {
			name = it.PersonID
		}
		if name == "" {
			name = "未知来源"
		}
		return name + "：" + it.Text
	case KindEpisode:
		return fmt.Sprintf("- [%s · %s] %s", scopeLabel(it.ScopeID, groupNames), formatEventTime(it.EventTS), it.Text)
	case KindRaw:
		name := names[it.PersonID]
		if name == "" {
			name = it.PersonID
		}
		if name == "" {
			name = "未知来源"
		}
		return fmt.Sprintf("- 原话（%s · %s）：%s", name, formatEventTime(it.EventTS), it.Text)
	default:
		return ""
	}
}

// scopeLabel 把 scope_id 渲染成来源标签：群聊尽量用群名，私聊统一标「私聊」。
func scopeLabel(scopeID string, cache map[string]string) string {
	kind, id, ok := strings.Cut(scopeID, ":")
	if !ok || id == "" {
		return "未知来源"
	}
	if kind == "private" {
		return "私聊"
	}
	if label, ok := cache[id]; ok {
		return label
	}
	label := "群" + id
	if g, err := storage.FindGroupByID("qq", id); err == nil && g != nil && g.Name != "" {
		label = g.Name
	}
	cache[id] = label
	return label
}

func formatEventTime(ms int64) string {
	if ms <= 0 {
		return "时间未知"
	}
	return time.UnixMilli(ms).Local().Format("01-02 15:04")
}
