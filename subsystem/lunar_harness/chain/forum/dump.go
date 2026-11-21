package forum

// dump.go 互助论坛的上下文导出：链与智能体共用唯一目标 mutual_forum。
//
// 链侧：记忆库「月华·论坛」分组的最近记录；
// 智能体侧：最近一次模型轮次的轮次 / 工具调用数 / 错误（MutualForum.LastRunSnapshot）。

import (
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

func init() {
	agentdump.Register(agentdump.Provider{
		ID:          "mutual_forum",
		Label:       "论坛协作",
		Group:       "逻辑链",
		Description: "互助论坛链的记忆库记录与智能体最近一次模型轮次（不含内部 api_key）",
		Export: func(includeImages bool) (any, error) {
			return forumSnapshot(0), nil
		},
	})
}

// forumSnapshot 汇总链侧记忆与智能体侧最近一次模型轮次。
// limit<=0 表示保留全部记录。
func forumSnapshot(limit int) map[string]any {
	records := forumMemoryRecords()
	if limit > 0 && len(records) > limit {
		records = records[len(records)-limit:]
	}
	return map[string]any{
		"kind":          "mutual-forum-memory",
		"generated_at":  time.Now().Format(time.RFC3339),
		"message_count": len(records),
		"records":       records,
		"last_run":      MutualForum.LastRunSnapshot(),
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
