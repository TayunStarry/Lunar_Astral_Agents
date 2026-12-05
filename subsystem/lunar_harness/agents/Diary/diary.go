package Diary

// diary.go 双人格共享日记的读写执行器。
//
// 语气与措辞由 DiaryWriter 按提示词生成，作者信息写进正文前缀，
// 统一存进记忆库的日记分组；读路径同样只查这一个分组，不按作者分库。
// 写成功后若发布开关打开，正文同时同步成一条 B 站动态（失败只告警）。

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/DiaryWriter"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// Execute 按分支执行写日记或读日记；author 是本次书写者的发言名（月华 / 琉璃）。
func Execute(ctx context.Context, author string, call agentdispatch.Call) agentdispatch.Result {
	switch strings.ToLower(call.Type) {
	case TypeWrite:
		return write(ctx, author, call)
	case TypeRead:
		return read(ctx, call)
	default:
		return agentdispatch.Failure("type 只能取 "+TypeWrite+" / "+TypeRead, call.Handle)
	}
}

// write 把最近 24 小时的记忆写成一篇日记并存入共享分组。
func write(ctx context.Context, author string, call agentdispatch.Call) agentdispatch.Result {
	if call.Details {
		return agentdispatch.Success(WriteScope, nil)
	}
	if call.Instruction == "" {
		return agentdispatch.Failure("instruction 不能为空，请说明今天想记什么", call.Handle)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	material := recentMemoryMaterial(now)
	if material == "" {
		return agentdispatch.Failure("最近 24 小时没有可写的记忆", call.Handle)
	}
	material += "\n\n【这次想记的】\n" + agentdispatch.WithHandles(call.Instruction, call.Handle)

	body, err := DiaryWriter.Write(ctx, DiaryWriter.Request{Material: material})
	if err != nil {
		return agentdispatch.Failure("日记没有写成："+err.Error(), call.Handle)
	}
	record := memory.ContextRecord{
		Subject: "《日记·" + now.Format(dateLayout) + "》",
		Detail:  memory.WithSpeakerPrefix(author, body),
	}
	if _, err := memory.StoreChatRecord(ctx, memory.ChatRecord{
		Speaker: memory.GroupDiary,
		Role:    memory.RoleAssistant,
		Content: record.String(),
	}); err != nil {
		return agentdispatch.PartialFailure("日记已写好但没能存进记忆库："+err.Error(), body, call.Handle)
	}
	syncDynamic(body)
	return agentdispatch.Success(body, call.Handle)
}

// syncDynamic 把日记正文同步成一条 B 站动态。
//
// 只在发布开关打开时同步；任何失败都只打 Warn 后跳过，不影响写日记的结果。
func syncDynamic(body string) {
	text := strings.TrimSpace(body)
	if text == "" || !bilibili.AllowPublish() {
		return
	}
	if count := len([]rune(text)); count > dynamicMaxRunes {
		// 平台硬限制：B 站动态正文上限 2000 字，只在对外发布出口裁剪。
		text = string([]rune(text)[:dynamicMaxRunes])
		logger.Warn(logModule, "日记动态超过平台上限（%d 字），已按上限发布", count)
	}
	session := bilibili.Default()
	if err := session.EnsureOpen(); err != nil {
		logger.Warn(logModule, "日记动态没有发出去（B 站页面不可用）: %v", err)
		return
	}
	if _, err := bilibili.PublishDynamic(session, text); err != nil {
		logger.Warn(logModule, "日记动态没有发出去: %v", err)
		return
	}
	logger.Info(logModule, "日记已同步成 B 站动态")
}

// read 按关键词或时间段召回共享日记。
func read(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
	if call.Details {
		return agentdispatch.Success(ReadScope, nil)
	}
	if call.Instruction == "" {
		return agentdispatch.Failure("instruction 不能为空，请说明要回忆哪段时间或哪件事", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	entries, err := memory.SingleUserContextMemory(ctx, memory.GroupDiary, call.Instruction, recallTopK)
	if err != nil {
		return agentdispatch.Failure("日记暂时找不出来："+err.Error(), nil)
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		content := strings.TrimSpace(entry.Content)
		if content == "" {
			continue
		}
		stamp := time.Unix(entry.Timestamp, 0).Format(recallStampLayout)
		lines = append(lines, "- ["+stamp+"] "+content)
	}
	if len(lines) == 0 {
		return agentdispatch.Success("没有找到相关的日记。", nil)
	}
	return agentdispatch.Success(strings.Join(lines, "\n"), nil)
}

// recentMemoryMaterial 把最近一个时间窗内的记忆按分组排版成日记素材。
//
// 日记分组本身不再作为素材，避免把往期日记当成新经历；表情包分区描述的不是经历，
// 同样跳过；其余分组全部保留原文。
func recentMemoryMaterial(now time.Time) string {
	since := now.Add(-window).Unix()
	grouped := make(map[string][]memory.ConsolidationItem)
	for _, item := range memory.ListConsolidationItems() {
		if item.Timestamp < since {
			continue
		}
		if item.Namespace == memory.GroupDiary || item.Namespace == memory.EmojiPartition {
			continue
		}
		if strings.TrimSpace(item.Content) == "" {
			continue
		}
		grouped[item.Namespace] = append(grouped[item.Namespace], item)
	}
	if len(grouped) == 0 {
		return ""
	}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Strings(names)

	var builder strings.Builder
	for _, name := range names {
		items := grouped[name]
		sort.SliceStable(items, func(i, j int) bool { return items[i].Timestamp < items[j].Timestamp })
		builder.WriteString("## ")
		builder.WriteString(name)
		builder.WriteString("\n")
		for _, item := range items {
			stamp := time.Unix(item.Timestamp, 0).Format(stampLayout)
			fmt.Fprintf(&builder, "- [%s] %s\n", stamp, strings.TrimSpace(item.Content))
		}
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}
