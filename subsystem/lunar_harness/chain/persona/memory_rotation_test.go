package persona

// memory_rotation_test.go 轮转管线的关键行为：分用户价值过滤、超长条目的有损压缩、
// 智能体标准化结果落成条目、摘要只出现在窗口顶部且不进入历史。

import (
	"context"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/engine/memory"
)

func TestFilterRotationItemsPerUser(t *testing.T) {
	items := []rotationItem{
		{Namespace: "月华", Role: RoleUser, Content: "嗯"},
		{Namespace: "月华", Role: RoleUser, Content: "今天去了栖霞山"},
		{Namespace: "月华", Role: RoleUser, Content: "今天去了栖霞山"},
		{Namespace: "琉璃", Role: RoleUser, Content: "今天去了栖霞山"},
		{Namespace: "琉璃", Role: RoleUser, Content: "@F.3"},
		{Namespace: "  ", Role: RoleUser, Content: "没有分区"},
	}
	kept, stats := filterRotationItems(items)
	if len(kept) != 2 {
		t.Fatalf("应按用户各保留 1 条，实际 %d: %+v", len(kept), kept)
	}
	if stats.Total != 6 || stats.Kept != 2 {
		t.Fatalf("统计不符: %+v", stats)
	}
	if stats.Dropped["月华"] != 2 || stats.Dropped["琉璃"] != 1 {
		t.Fatalf("分用户丢弃数不符: %+v", stats.Dropped)
	}
}

func TestLifeEventBubbleDroppedFromMemoryRotation(t *testing.T) {
	messages := []PostMessage{
		{Role: RoleUser, Source: lifeEventBubbleSource, Content: "生活片段 · 傍晚的旧唱片机\n书房 · 10:00\n两人在书房整理旧箱子时发现一台落灰的旧唱片机。"},
		{Role: RoleUser, Source: lifeEventSource, ContextOnly: true, Content: "## 生活事件决策卡\n已执行操作与已发生事件"},
		{Role: RoleUser, Content: "[用户: 小月]: 今天去了栖霞山"},
	}
	items := rotationItemsFromMessages(messages)
	kept, stats := filterRotationItems(items)
	if len(kept) != 1 || kept[0].Namespace != "小月" {
		t.Fatalf("事件气泡应在入库前被遗弃，仅保留用户发言，实际: %+v", kept)
	}
	if stats.Dropped[""] != 1 {
		t.Fatalf("应因无用户名丢弃 1 条事件气泡，实际: %+v", stats.Dropped)
	}
}

func TestCompressMemoryTextIsLossyButBounded(t *testing.T) {
	sentence := strings.Repeat("第一句写的是周末去栖霞山看红叶。", 40)
	for _, text := range []string{sentence, strings.Repeat("长", 600)} {
		got := compressMemoryText(text, memory.MaxRetainedRunes)
		if count := len([]rune(got)); count > memory.MaxRetainedRunes {
			t.Fatalf("压缩结果超过上限: %d", count)
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("有损压缩应以省略号标记: %q", got)
		}
		if !strings.HasPrefix(text, strings.TrimSuffix(got, "…")) {
			t.Fatalf("压缩结果必须是原文开头，不能编造: %q", got)
		}
	}
}

func TestOversizeEntryDroppedWhenCompressionFails(t *testing.T) {
	previousStandardize := rotationStandardizeHook
	previousFit := rotationFitHook
	rotationStandardizeHook = func(_ context.Context, _ []string, _ int) (MemoryOrganizer.BatchResult, error) {
		return MemoryOrganizer.BatchResult{
			Entries: []string{"保留的正常条目", strings.Repeat("长", memory.MaxRetainedRunes+20)},
		}, nil
	}
	rotationFitHook = func(_ context.Context, _ string, _ int) ([]string, error) {
		return nil, context.DeadlineExceeded
	}
	t.Cleanup(func() {
		rotationStandardizeHook = previousStandardize
		rotationFitHook = previousFit
	})

	records, err := standardizeRotationItems(context.Background(), []rotationItem{
		{Namespace: "月华", Role: RoleUser, Content: "一条普通记忆", Timestamp: 5},
		{Namespace: "月华", Role: RoleUser, Content: "一条超长记忆", Timestamp: 6},
	})
	if err != nil {
		t.Fatalf("单条压缩失败不应让整轮任务失败: %v", err)
	}
	if len(records) != 1 || records[0].Content != "保留的正常条目" {
		t.Fatalf("超长条目应被丢弃，正常条目保留，实际 %+v", records)
	}
}

func TestStandardizeRotationItemsMergesAndSplits(t *testing.T) {
	previousStandardize := rotationStandardizeHook
	previousFit := rotationFitHook
	rotationStandardizeHook = func(_ context.Context, contents []string, _ int) (MemoryOrganizer.BatchResult, error) {
		if len(contents) != 2 {
			t.Fatalf("应按批提交，实际 %d 条", len(contents))
		}
		return MemoryOrganizer.BatchResult{
			Entries: []string{"周末约好去栖霞山看红叶", strings.Repeat("长", memory.MaxRetainedRunes+20)},
			Dropped: 1,
		}, nil
	}
	rotationFitHook = func(_ context.Context, _ string, _ int) ([]string, error) {
		return []string{"长条目拆出的第一件事", "长条目拆出的第二件事"}, nil
	}
	t.Cleanup(func() {
		rotationStandardizeHook = previousStandardize
		rotationFitHook = previousFit
	})

	records, err := standardizeRotationItems(context.Background(), []rotationItem{
		{Namespace: "月华", Role: RoleUser, Content: "周末去栖霞山", Timestamp: 100},
		{Namespace: "月华", Role: RoleUser, Content: "约好一起看红叶", Timestamp: 120},
	})
	if err != nil {
		t.Fatalf("标准化失败: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("应得到 3 条最终记忆，实际 %d: %+v", len(records), records)
	}
	for _, record := range records {
		if record.Namespace != "月华" || record.Role != RoleUser {
			t.Fatalf("分区或角色漂移: %+v", record)
		}
		if record.Timestamp != 100 {
			t.Fatalf("必须保留该批最早时间 100，实际 %d", record.Timestamp)
		}
		if len([]rune(record.Content)) > memory.MaxRetainedRunes {
			t.Fatalf("最终条目超过上限: %q", record.Content)
		}
	}
}

func TestScrubRotationSummaryRemovesIdentifiers(t *testing.T) {
	summary := "月华：约好去栖霞山。琉璃发来 @F.12:红叶.jpg，说周末见。"
	got := scrubRotationSummary(summary, []rotationItem{
		{Namespace: "月华"},
		{Namespace: "琉璃"},
	})
	if strings.Contains(got, "月华") || strings.Contains(got, "琉璃") || strings.Contains(got, "@F.12") {
		t.Fatalf("摘要仍带用户标识: %q", got)
	}
	if !strings.Contains(got, "对方") || !strings.Contains(got, "附件") {
		t.Fatalf("摘要应保留语义占位: %q", got)
	}
}

func TestRotationSummaryAtTopOfWindow(t *testing.T) {
	builder := &ModelBuilder{ContextLimit: 128, SystemPrompt: "系统提示"}
	builder.Messages = []PostMessage{{Role: RoleUser, Content: "保留的历史消息"}}
	builder.setRotationSummary("更早聊到周末去栖霞山看红叶，约好带相机。")

	assembled := builder.assembleMessages()
	if len(assembled) != 3 {
		t.Fatalf("应为 系统 + 摘要 + 历史 三条，实际 %d", len(assembled))
	}
	if assembled[0].Role != RoleSystem {
		t.Fatalf("首条必须是系统提示词，实际 %q", assembled[0].Role)
	}
	summary, ok := assembled[1].Content.(string)
	if !ok || !strings.Contains(summary, "压缩摘要") || !strings.Contains(summary, "栖霞山") {
		t.Fatalf("第二条应是窗口顶部摘要，实际 %+v", assembled[1])
	}
	if assembled[1].ID != "" || assembled[1].Speaker != "" {
		t.Fatalf("摘要不得携带消息 ID 或用户标识: %+v", assembled[1])
	}
	if assembled[2].Content != "保留的历史消息" {
		t.Fatalf("历史必须排在摘要之后，实际 %+v", assembled[2])
	}
	if len(builder.Messages) != 1 {
		t.Fatalf("摘要不得写入历史窗口，实际窗口 %d 条", len(builder.Messages))
	}
}
