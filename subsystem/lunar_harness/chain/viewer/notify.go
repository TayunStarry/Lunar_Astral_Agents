package viewer

// notify.go 被动消息的场景、提示材料与日志辅助（回应链路见 reply_delivery.go）。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/viewer/ViewerCritic"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// inboxBrief 通知条目的关键字段摘要（失败日志排查用）
func inboxBrief(item inboxItem) string {
	return fmt.Sprintf("type=%d oid=%s src=%s root=%s target=%s uri=%s",
		item.Type, item.Oid, item.SourceID, item.RootID, item.TargetID, item.URI)
}

// generateInboxReply 按场景生成一句自然回应（人设由智能体自行注入）。
//
// 素材只包含这段评论线程里的消息往来：月华原来发的内容、线程里的其他消息与
// 当前要回应的消息。视频内容、视频印象、简介与弹幕都不进入回应上下文。
func generateInboxReply(item inboxItem, thread []bilibili.Comment) (string, error) {
	scene := inboxScene(item)
	text, err := ViewerCritic.InboxReply(context.Background(), ViewerCritic.InboxInput{
		Scene: scene, Material: inboxReplyMaterial(item, thread), Model: modelPrimary,
	})
	if err != nil {
		return "", err
	}
	return finishComment(text, dynamicCommentMaxRunes), nil
}

// inboxReplyMaterial 把这段评论线程的消息排成回应材料。
//
// 顺序固定为：月华原来发的内容 → 线程里已出现的消息 → 当前要回应的消息。
// 只保留消息原文，不拼视频标题以外的任何视频信息；相同正文只出现一次。
func inboxReplyMaterial(item inboxItem, thread []bilibili.Comment) string {
	var builder strings.Builder
	builder.WriteString("## 消息往来\n\n")
	seen := make(map[string]bool)
	write := func(speaker, content string) {
		content = strings.TrimSpace(content)
		if content == "" || seen[content] {
			return
		}
		seen[content] = true
		if speaker = strings.TrimSpace(speaker); speaker == "" {
			builder.WriteString("- ")
			builder.WriteString(content)
			builder.WriteString("\n")
			return
		}
		builder.WriteString("- ")
		builder.WriteString(speaker)
		builder.WriteString("：")
		builder.WriteString(content)
		builder.WriteString("\n")
	}
	write("我原来发的内容", item.MyContent)
	for _, comment := range thread {
		write(comment.User, comment.Content)
	}
	speaker := strings.TrimSpace(item.User)
	if speaker == "" {
		speaker = "对方"
	}
	write(speaker, item.Message)
	return strings.TrimSpace(builder.String())
}

// loadInboxThread 读取当前消息所在根评论下的全部子回复。
//
// 会话不支持页面请求、缺少根评论或接口失败时返回 nil，只记日志，
// 由调用方退化为「当前消息 + 我原来发的内容」，不影响回应主流程。
func loadInboxThread(session autoRespondSession, item inboxItem) []bilibili.Comment {
	fetcher, ok := session.(bilibili.Fetcher)
	if !ok {
		return nil
	}
	root, _, ok := replyIDs(item)
	if !ok {
		return nil
	}
	comments, err := bilibili.SubReplies(fetcher, item.Type, item.Oid, root, 0)
	if err != nil {
		logger.Warn("BilibiliViewer", "读取回应线程失败（只用当前消息）: %v", err)
		return nil
	}
	return comments
}

// inboxScene 互动发生的场景描述。
func inboxScene(item inboxItem) string {
	venue := "视频评论区"
	switch {
	case item.Venue == "dynamic" || item.Type == 17 || item.Type == 11:
		venue = "动态区"
	case item.Venue == "article" || item.Type == 12:
		venue = "专栏评论区"
	}
	if item.Title != "" {
		return "《" + item.Title + "》的" + venue
	}
	return venue
}

// displayTitle 运行时标题里的位置名；没有标题时按场景回退。
func (item inboxItem) displayTitle() string {
	if title := strings.TrimSpace(item.Title); title != "" {
		return title
	}
	switch {
	case item.Venue == "dynamic" || item.Type == 17 || item.Type == 11:
		return "我的动态"
	case item.Venue == "article" || item.Type == 12:
		return "我的专栏"
	}
	return "我的视频"
}

// replyMemoryText 一轮消息互动写入记忆库的正文：对方说了什么、月华怎么回应。
func replyMemoryText(item inboxItem, reply string) string {
	user := strings.TrimSpace(item.User)
	if user == "" {
		user = "对方"
	}
	lines := make([]string, 0, 2)
	if message := strings.TrimSpace(item.Message); message != "" {
		lines = append(lines, user+"对月华说：“"+message+"”")
	}
	lines = append(lines, "月华回应：“"+strings.TrimSpace(reply)+"”")
	return memory.ContextRecord{
		Subject: inboxScene(item),
		Detail:  strings.Join(lines, "；"),
	}.String()
}

// recordReplyMemory 记录一轮消息互动（对方的话与自己的回应）；失败只写日志。
func recordReplyMemory(ctx context.Context, deps autoRespondDeps, item inboxItem, reply string) {
	if deps.recordMemory == nil || strings.TrimSpace(reply) == "" {
		return
	}
	if err := deps.recordMemory(ctx, replyMemoryText(item, reply)); err != nil {
		logger.Warn("BilibiliViewer", "写入 B 站回应记忆失败: %v", err)
	}
}
