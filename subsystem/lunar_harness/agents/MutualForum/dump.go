package MutualForum

// dump.go 互助论坛的上下文导出：记忆库「月华·论坛」记录 + 最近一次模型轮次。
//
// 论坛编排层已解散，论坛只作为月华的工具入口存在，因此导出归本包。

import (
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

func init() {
	agentdump.Register(agentdump.Provider{
		ID:          "mutual_forum",
		Label:       roleLabel,
		Group:       "Go 智能体",
		Description: "互助论坛的记忆库记录与最近一次模型轮次（不含内部 api_key）",
		Export: func(includeImages bool) (any, error) {
			return forumSnapshot(), nil
		},
	})
}

// forumSnapshot 汇总记忆库记录与智能体侧最近一次模型轮次。
func forumSnapshot() map[string]any {
	records := forumMemoryRecords()
	return map[string]any{
		"kind":          "mutual-forum-memory",
		"generated_at":  time.Now().Format(time.RFC3339),
		"message_count": len(records),
		"records":       records,
		"last_run":      LastRunSnapshot(),
	}
}

// forumMemoryRecords 读取「月华·论坛」分组的记录，按时间升序。
func forumMemoryRecords() []memory.ConsolidationItem {
	items := memory.ListConsolidationItems()
	records := make([]memory.ConsolidationItem, 0)
	for _, item := range items {
		if item.Namespace != memory.GroupForum || strings.TrimSpace(item.Content) == "" {
			continue
		}
		records = append(records, item)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Timestamp == records[j].Timestamp {
			return records[i].ID < records[j].ID
		}
		return records[i].Timestamp < records[j].Timestamp
	})
	return records
}
