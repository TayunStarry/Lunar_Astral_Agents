package life

// memory_context.go 生活链的跨轮记忆读写。
//
// 创作、演绎、论坛的详细上下文统一落在记忆库对应分组；链只负责把上下文组织成
// 统一记录写入，或按当前需求召回后在指令里给出一段参考。运行时消息只保留短标题。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

const (
	// creativeMemoryTopK 创作前召回的记忆条数。
	creativeMemoryTopK = 3
	// forumMemoryTopK 论坛前召回的记忆条数。
	forumMemoryTopK = 5
)

// recordLifeMemory 写入一条链路记忆；失败只记日志，不影响主流程。
func recordLifeMemory(ctx context.Context, group string, record memory.ContextRecord) {
	if _, err := memory.StoreUserChatRecord(ctx, group, record.String()); err != nil {
		logger.Warn(Module, "[记忆] 写入 %s 失败: %v", group, err)
	}
}

// recallLifeMemory 从指定分组召回相关记忆，渲染成带时间的条目列表。
func recallLifeMemory(ctx context.Context, group, query string, topK int) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	entries, err := memory.SingleUserContextMemory(ctx, group, query, topK)
	if err != nil {
		logger.Warn(Module, "[记忆] 召回 %s 失败: %v", group, err)
		return ""
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		content := strings.TrimSpace(entry.Content)
		if content == "" {
			continue
		}
		stamp := time.Unix(entry.Timestamp, 0).Format("2006-01-02 15:04")
		lines = append(lines, "- ["+stamp+"] "+content)
	}
	return strings.Join(lines, "\n")
}

// recordForumAutoReplies 把论坛自动回应的完整上下文写入「月华·论坛」。
func recordForumAutoReplies(ctx context.Context, replies []MutualForum.RepliedItem) {
	for _, item := range replies {
		lines := make([]string, 0, 2)
		if actor := strings.TrimSpace(item.Actor); actor != "" {
			lines = append(lines, "对方（"+actor+"）说：“"+strings.TrimSpace(item.Incoming)+"”")
		} else {
			lines = append(lines, "对方说：“"+strings.TrimSpace(item.Incoming)+"”")
		}
		lines = append(lines, "月华的回复：“"+strings.TrimSpace(item.Reply)+"”")
		recordLifeMemory(ctx, memory.GroupForum, memory.ContextRecord{
			Subject: "《" + strings.TrimSpace(item.TopicTitle) + "》",
			Detail:  strings.Join(lines, "；"),
			Link:    strings.TrimSpace(item.Link),
		})
	}
}
