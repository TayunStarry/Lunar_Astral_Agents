package persona

// context_budget_test.go 上下文容量治理的优先级：工具回执 → 提前轮转 → 超长消息压缩。

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestContextBudgetClearsToolReceiptsBeforeRotation(t *testing.T) {
	resetUnreadRecords(t)
	builder := &ModelBuilder{
		ContextLimit:      maxCacheMessages,
		ContextRuneBudget: 1000,
		ArchiveDiscarded:  true,
		SystemPrompt:      strings.Repeat("系", 100),
	}
	builder.Messages = []PostMessage{
		{Role: RoleUser, Content: strings.Repeat("早", 300)},
		{Role: RoleAssistant, ToolCalls: []ToolCallItem{{ID: "c1", Type: "function", Function: ToolCallFunction{Name: "read_file", Arguments: strings.Repeat("a", 50)}}}},
		{Role: RoleTool, Content: strings.Repeat("晴", 600), ToolCallID: "c1"},
		{Role: RoleAssistant, Content: "查到了"},
	}
	builder.writeContext(PostMessage{Role: RoleUser, Content: strings.Repeat("新", 50)})

	for _, message := range builder.Messages {
		if message.Role == RoleTool {
			t.Fatalf("工具回执应最先被清除: %+v", builder.Messages)
		}
	}
	if got := len(readUnreadRecords()); got != 0 {
		t.Fatalf("清掉工具回执已足够，不应提前轮转，实际轮转 %d 条", got)
	}
}

func TestContextBudgetRotatesOldestBeforeCountLimit(t *testing.T) {
	resetUnreadRecords(t)
	builder := &ModelBuilder{
		ContextLimit:      maxCacheMessages,
		ContextRuneBudget: 1000,
		ArchiveDiscarded:  true,
		SystemPrompt:      strings.Repeat("系", 100),
	}
	for i := 1; i <= 10; i++ {
		builder.Messages = append(builder.Messages, PostMessage{
			Role:    RoleUser,
			Content: fmt.Sprintf("第%d条", i) + strings.Repeat("字", 96),
		})
	}
	builder.writeContext(PostMessage{Role: RoleUser, Content: "新的"})

	discarded := readUnreadRecords()
	if len(discarded) == 0 {
		t.Fatalf("字符预算吃紧时应提前轮转，实际没有任务")
	}
	if len(builder.Messages) >= 11 {
		t.Fatalf("窗口应已收缩，实际仍有 %d 条", len(builder.Messages))
	}
	if first, _ := builder.Messages[0].Content.(string); !strings.HasPrefix(first, "第7条") {
		t.Fatalf("窗口应从更早的历史之后开始，实际首条 %q", first)
	}
}

func TestOversizedUserMessageArchivedAsHandle(t *testing.T) {
	previous := contextArchiveTextHook
	contextArchiveTextHook = func(string, int64) (string, error) { return "@D.042", nil }
	t.Cleanup(func() { contextArchiveTextHook = previous })

	body := strings.Repeat("开", userMessageOversizeRunes+100) + "结尾"
	message := PostMessage{Role: RoleUser, Content: body}
	builder := &ModelBuilder{}
	builder.shrinkOversizedUserMessages(&message)

	got, _ := message.Content.(string)
	if !strings.Contains(got, "@D.042") {
		t.Fatalf("超长消息应保留资源句柄: %q", got)
	}
	if !strings.HasPrefix(got, strings.Repeat("开", 100)) {
		t.Fatalf("应保留原文开头: %q", got)
	}
	if len([]rune(got)) > oversizedHeadRunes+120 {
		t.Fatalf("存档后窗口里只应保留开头，实际 %d 字", len([]rune(got)))
	}
}

func TestOversizedUserMessageFallsBackToHeadAndTail(t *testing.T) {
	previous := contextArchiveTextHook
	contextArchiveTextHook = func(string, int64) (string, error) { return "", context.DeadlineExceeded }
	t.Cleanup(func() { contextArchiveTextHook = previous })

	body := strings.Repeat("头", oversizedHeadRunes+10) + strings.Repeat("中", userMessageOversizeRunes+1000) + strings.Repeat("尾", oversizedTailRunes+10)
	message := PostMessage{Role: RoleUser, Content: body}
	builder := &ModelBuilder{}
	builder.shrinkOversizedUserMessages(&message)

	got, _ := message.Content.(string)
	if !strings.Contains(got, "中间省略") {
		t.Fatalf("存档失败时应头尾保留并标注省略: %q", got)
	}
	if !strings.HasPrefix(got, strings.Repeat("头", 100)) || !strings.HasSuffix(got, strings.Repeat("尾", 100)) {
		t.Fatalf("头尾内容应保留: %q", got)
	}
	if strings.Contains(got, strings.Repeat("中", 100)) {
		t.Fatalf("中段不应继续占用窗口: %q", got)
	}
}

func TestOversizedMultimodalMessageKeepsImages(t *testing.T) {
	previous := contextArchiveTextHook
	contextArchiveTextHook = func(string, int64) (string, error) { return "@D.007", nil }
	t.Cleanup(func() { contextArchiveTextHook = previous })

	message := PostMessage{Role: RoleUser, Content: []ContentItem{
		{Type: ContentText, Text: strings.Repeat("长", userMessageOversizeRunes+10)},
		{Type: ContentImageURL, ResourceHandle: "@I.001"},
	}}
	builder := &ModelBuilder{}
	builder.shrinkOversizedUserMessages(&message)

	items := asItems(message.Content)
	if len(items) != 2 {
		t.Fatalf("文本项与图片项都应保留，实际 %+v", items)
	}
	if !strings.Contains(items[0].Text, "@D.007") {
		t.Fatalf("文本应替换为开头 + 句柄: %q", items[0].Text)
	}
	if items[1].Type != ContentImageURL || items[1].ResourceHandle != "@I.001" {
		t.Fatalf("图片项不得被改写: %+v", items[1])
	}
}

func TestDropToolReceiptsKeepsActiveTurn(t *testing.T) {
	messages := []PostMessage{
		{Role: RoleUser, Content: "上一轮"},
		{Role: RoleAssistant, ToolCalls: []ToolCallItem{{ID: "old"}}},
		{Role: RoleTool, Content: "旧回执", ToolCallID: "old"},
		{Role: RoleUser, Content: "这一轮"},
		{Role: RoleAssistant, ToolCalls: []ToolCallItem{{ID: "now"}}},
		{Role: RoleTool, Content: "当前回执", ToolCallID: "now"},
	}

	builder := &ModelBuilder{Messages: append([]PostMessage{}, messages...)}
	if dropped := builder.dropToolReceipts(true); dropped != 2 {
		t.Fatalf("应清掉当前轮之前的旧调用与旧回执，实际 %d", dropped)
	}
	if len(builder.Messages) != 4 {
		t.Fatalf("当前轮调用与回执必须保留，实际 %d 条: %+v", len(builder.Messages), builder.Messages)
	}
	if builder.Messages[len(builder.Messages)-1].Role != RoleTool {
		t.Fatalf("最后一条应保留当前工具回执: %+v", builder.Messages)
	}
	if len(builder.Messages[len(builder.Messages)-2].ToolCalls) == 0 {
		t.Fatalf("当前轮的调用消息必须保留: %+v", builder.Messages)
	}

	builder = &ModelBuilder{Messages: append([]PostMessage{}, messages...)}
	if dropped := builder.dropToolReceipts(false); dropped != 4 {
		t.Fatalf("轮次结束后应清掉全部工具调用与回执，实际 %d", dropped)
	}
	if len(builder.Messages) != 2 {
		t.Fatalf("只应留下两条用户消息，实际 %+v", builder.Messages)
	}
	for _, message := range builder.Messages {
		if message.Role == RoleTool {
			t.Fatalf("不应残留工具回执: %+v", builder.Messages)
		}
		if len(message.ToolCalls) > 0 {
			t.Fatalf("工具调用应一并清掉: %+v", builder.Messages)
		}
	}
}
