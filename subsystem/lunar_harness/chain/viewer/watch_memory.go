package viewer

// watch_memory.go 把一次观看的有价值结果写进记忆库。
//
// 每条记忆是一段自洽的纯文本：对象标题 + 发生了什么（这段视频讲了什么、
// 月华说了什么、写了什么）。来源、动作、结果、分段这类机械字段一律不写；
// 正文不做长度截断，排版统一交给 memory.ContextRecord 压成单段。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// MemoryText 本次观看写入记忆库的正文：这段视频讲了什么。
//
// 没有看成（未触发）时返回空串，调用方据此跳过写入。
func (o WatchOutcome) MemoryText() string {
	if !o.Triggered {
		return ""
	}
	if points := impressionPoints(o.Impression); points != "" {
		return points
	}
	return "看完了这段视频。"
}

// impressionPoints 从「视频印象」里取出记忆需要的两行：视频内容与氛围。
//
// 视频印象按 Markdown 分节（## 视频元数据 / ## 社区互动 / ## 视频内容 /
// ## 整体印象 / ## 氛围）。内容优先取画面与整体印象，都缺失时退回元数据里的简介。
func impressionPoints(impression string) string {
	sections := markdownSections(impression)
	content := strings.TrimSpace(sections["视频内容"])
	if summary := strings.TrimSpace(sections["整体印象"]); summary != "" {
		if content != "" {
			content += " "
		}
		content += summary
	}
	if content == "" {
		content = introLine(sections["视频元数据"])
	}
	kept := make([]string, 0, 2)
	if content = foldSpaces(content); content != "" {
		kept = append(kept, "视频内容："+content)
	}
	if tone := foldSpaces(sections["氛围"]); tone != "" {
		kept = append(kept, "氛围："+tone)
	}
	return strings.Join(kept, "；")
}

// foldSpaces 把多行文本折成一行，保证记忆正文保持单段。
func foldSpaces(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// markdownSections 把 Markdown 文本按二级标题切分成节。
func markdownSections(text string) map[string]string {
	sections := map[string]string{}
	current := ""
	var builder strings.Builder
	flush := func() {
		if current != "" {
			sections[current] = strings.TrimSpace(builder.String())
		}
		builder.Reset()
	}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "## ") {
			flush()
			current = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			continue
		}
		if current == "" {
			continue
		}
		builder.WriteString(raw)
		builder.WriteString("\n")
	}
	flush()
	return sections
}

// introLine 从视频元数据里取简介，作为内容缺失时的兜底。
func introLine(meta string) string {
	for _, raw := range strings.Split(meta, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "- 简介：") {
			return strings.TrimSpace(strings.TrimPrefix(line, "- 简介："))
		}
	}
	return ""
}

// storeWatchMemory 生产实现：写入记忆库的「月华·观影」用户域。
//
// 观影记录是月华自己的经历，用固定用户名独立成域，
// 既不会混进聊天对象分区，也能被评论、动态和人格对话按同一域名检索到。
func storeWatchMemory(ctx context.Context, text string) error {
	_, err := memory.StoreUserChatRecord(ctx, memory.GroupWatch, text)
	return err
}

// watchCommentMemoryText 已发布的评论写入记忆库的正文。
//
// BV 号已经在对象标题里，视频身份足够定位，不再额外附完整链接。
func watchCommentMemoryText(title, bv, comment string) string {
	return memory.ContextRecord{
		Subject: watchSubject(title, bv),
		Detail:  "月华发的评论：“" + strings.TrimSpace(comment) + "”",
	}.String()
}

// watchDynamicMemoryText 已发布的阶段动态写入记忆库的正文。
func watchDynamicMemoryText(text string) string {
	return memory.ContextRecord{
		Subject: "《观影阶段总结》",
		Detail:  "月华写的动态：“" + strings.TrimSpace(text) + "”",
	}.String()
}

// watchSubject 视频在记忆里的对象描述。
func watchSubject(title, bv string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "一段视频"
	}
	if bv = strings.TrimSpace(bv); bv != "" {
		return "《" + title + "》（" + bv + "）"
	}
	return "《" + title + "》"
}

// watchMemoryMatches 用「视频印象」回查「月华·观影」分区，返回相关度最高的若干条记忆。
//
// 评论与阶段动态都以此接上此前看过的内容；不做长度截断。
// 检索失败只记日志，不阻断主流程。
func watchMemoryMatches(ctx context.Context, impression string) string {
	query := strings.TrimSpace(impression)
	if query == "" {
		return ""
	}
	entries, err := memory.SingleUserContextMemory(ctx, memory.GroupWatch, query, 0)
	if err != nil {
		logger.Warn("BilibiliViewer", "检索观影记忆失败: %v", err)
		return ""
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		if content := strings.TrimSpace(entry.Content); content != "" {
			lines = append(lines, "- "+content)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// recordWatchMemory 把本次观看的有价值结果写进记忆库；失败只写日志与说明，不阻断观看流程。
func recordWatchMemory(ctx context.Context, deps watchDeps, out *WatchOutcome) {
	if deps.recordMemory == nil {
		return
	}
	text := out.MemoryText()
	if text == "" {
		return
	}
	record := memory.ContextRecord{
		Subject: watchSubject(out.Title, out.BV),
		Detail:  text,
	}
	if err := deps.recordMemory(ctx, record.String()); err != nil {
		logger.Warn("BilibiliViewer", "写入观影记忆失败: %v", err)
		out.Note = joinNote(out.Note, "写入观影记忆失败: "+err.Error())
	}
}
