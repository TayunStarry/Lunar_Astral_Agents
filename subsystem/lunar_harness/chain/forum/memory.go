package forum

// memory.go 论坛链的记忆库读写。
//
// 读：按本次需求从「月华·论坛」分组召回最近相关的论坛经历；
// 写：每轮结束后把需求、答复与运行时动作写成统一上下文记录。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// defaultLoadMemoryContext 从记忆库召回论坛经历，渲染为带时间的条目列表。
func defaultLoadMemoryContext(ctx context.Context, instruction string) string {
	entries, err := memory.SingleUserContextMemory(ctx, memory.GroupForum, instruction, forumMemoryTopK)
	if err != nil {
		logger.Warn("MutualForum", "召回论坛记忆失败: %v", err)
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

// defaultRecordMemory 把一条论坛记忆写入「月华·论坛」分组。
func defaultRecordMemory(ctx context.Context, record memory.ContextRecord) error {
	_, err := memory.StoreUserChatRecord(ctx, memory.GroupForum, record.String())
	return err
}

// forumRoundRecord 一轮论坛问答写入记忆库的上下文。
func forumRoundRecord(instruction, answer string) memory.ContextRecord {
	return memory.ContextRecord{
		Subject: "《互助论坛》",
		Detail:  "本次需求：" + strings.TrimSpace(instruction) + "；最终答复：" + strings.TrimSpace(answer),
	}
}
