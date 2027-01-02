package MemoryOrganizer

// agent_test.go 轮转摘要不走工具调用：模型直接输出正文，空响应或长度异常自动重试。

import (
	"context"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// stubNativeChat 临时替换进程内模型调用，隔离真实模型。
func stubNativeChat(t *testing.T, fn agentbase.NativeChatFunc) {
	t.Helper()
	agentbase.SetNativeChat(fn)
	t.Cleanup(func() {
		agentbase.SetNativeChat(nil)
	})
}

// TestSummarizeUsesPlainTextWithoutTools 摘要请求不携带工具声明，直接采纳正文。
func TestSummarizeUsesPlainTextWithoutTools(t *testing.T) {
	var got agentbase.StreamRequest
	stubNativeChat(t, func(_ context.Context, req agentbase.StreamRequest, _ func(kind, text string)) (agentbase.Reply, error) {
		got = req
		return agentbase.Reply{Text: "对方约好周末去栖霞山看红叶，并提到下次一起带相机。"}, nil
	})

	summary, err := Summarize(context.Background(), "", []SummaryInput{
		{Speaker: "月华", Timestamp: 1730000000, Content: "周末去栖霞山看红叶"},
	}, SummaryMaxRunes)
	if err != nil {
		t.Fatalf("摘要生成失败: %v", err)
	}
	if !strings.Contains(summary, "栖霞山") {
		t.Fatalf("摘要正文不正确: %q", summary)
	}
	if got.Tools != nil {
		t.Fatalf("摘要请求不应携带工具声明: %#v", got.Tools)
	}
	if got.ToolChoice != "" {
		t.Fatalf("摘要请求不应强制工具选择: %q", got.ToolChoice)
	}
	messages, ok := got.Messages.([]agentbase.Message)
	if !ok || len(messages) != 2 {
		t.Fatalf("摘要请求消息结构不正确: %#v", got.Messages)
	}
	if !strings.Contains(agentbase.StringOf(messages[0].Content), "轮转摘要") {
		t.Fatalf("摘要请求缺少记忆整理提示词: %q", agentbase.StringOf(messages[0].Content))
	}
}

// TestSummarizeRetriesEmptyReply 模型返回空正文时按统一重试策略重新调用。
func TestSummarizeRetriesEmptyReply(t *testing.T) {
	calls := 0
	stubNativeChat(t, func(_ context.Context, _ agentbase.StreamRequest, _ func(kind, text string)) (agentbase.Reply, error) {
		calls++
		if calls == 1 {
			return agentbase.Reply{}, nil
		}
		return agentbase.Reply{Text: "对方之前约好一起整理旧照片，并决定周末完成。"}, nil
	})

	summary, err := Summarize(context.Background(), "", []SummaryInput{
		{Speaker: "月华", Content: "周末一起整理旧照片"},
	}, SummaryMaxRunes)
	if err != nil {
		t.Fatalf("重试后摘要仍失败: %v", err)
	}
	if calls != 2 {
		t.Fatalf("空响应应触发一次重试，实际调用 %d 次", calls)
	}
	if !strings.Contains(summary, "旧照片") {
		t.Fatalf("摘要正文不正确: %q", summary)
	}
}

// TestSummaryFromReplyRejectsOversize 摘要长度失控时必须报错，交由重试或旧摘要兜底。
func TestSummaryFromReplyRejectsOversize(t *testing.T) {
	reply := agentbase.Reply{Text: strings.Repeat("字", SummaryMaxRunes*2+1)}
	if _, err := summaryFromReply(reply, SummaryMaxRunes); err == nil {
		t.Fatal("超长摘要应被拒绝")
	}
}

// TestStandardizeAcceptsEntriesAsString 模型把 entries 写成多行字符串（含序号、dropped 写成字符串）时照常解析。
func TestStandardizeAcceptsEntriesAsString(t *testing.T) {
	stubNativeChat(t, func(_ context.Context, _ agentbase.StreamRequest, _ func(kind, text string)) (agentbase.Reply, error) {
		return agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
			Type: "function",
			Function: agentbase.ToolFunction{
				Name:      batchToolName,
				Arguments: `{"entries":"1. 对方喜欢猫\n2、约定周末看电影","dropped":"1"}`,
			},
		}}}, nil
	})
	result, err := Standardize(context.Background(), []string{"对方喜欢猫", "约定周末看电影", "嗯"}, 256)
	if err != nil {
		t.Fatalf("多行字符串 entries 应可解析: %v", err)
	}
	if len(result.Entries) != 2 || result.Dropped != 1 {
		t.Fatalf("解析结果不正确: %+v", result)
	}
	if result.Entries[0] != "对方喜欢猫" || result.Entries[1] != "约定周末看电影" {
		t.Fatalf("行首序号应被剥离且内容完整: %q", result.Entries)
	}
}

// TestStandardizeRetriesUnparseableToolArgs 工具参数无法解析时由统一重试机制重新调用，而不是让整轮任务失败。
func TestStandardizeRetriesUnparseableToolArgs(t *testing.T) {
	calls := 0
	stubNativeChat(t, func(_ context.Context, _ agentbase.StreamRequest, _ func(kind, text string)) (agentbase.Reply, error) {
		calls++
		if calls == 1 {
			return agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
				Type:     "function",
				Function: agentbase.ToolFunction{Name: batchToolName, Arguments: `{"entries":123,"dropped":0}`},
			}}}, nil
		}
		return agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
			Type:     "function",
			Function: agentbase.ToolFunction{Name: batchToolName, Arguments: `{"entries":["对方喜欢猫"],"dropped":0}`},
		}}}, nil
	})
	result, err := Standardize(context.Background(), []string{"对方喜欢猫"}, 256)
	if err != nil {
		t.Fatalf("重试后应成功: %v", err)
	}
	if calls != 2 {
		t.Fatalf("无效工具参数应触发一次重试，实际调用 %d 次", calls)
	}
	if len(result.Entries) != 1 || result.Entries[0] != "对方喜欢猫" {
		t.Fatalf("重试结果不正确: %+v", result)
	}
}
