package agentbase

// 进程内推理只回填 Text 时，Reply.Message 也必须带上正文：
// ChatStream / ChatWithRetry 读的是 Message.Content，缺了它会把有输出的调用判成空内容。

import (
	"context"
	"testing"
)

func TestNativeReplyFillsMessageContent(t *testing.T) {
	SetNativeChat(func(_ context.Context, _ StreamRequest, emit func(kind, text string)) (Reply, error) {
		emit("content", "一张白发猫耳少女的立绘")
		return Reply{Text: "一张白发猫耳少女的立绘"}, nil
	})
	defer SetNativeChat(nil)

	reply, err := Stream(context.Background(), StreamRequest{
		Model:     "primary_reasoning",
		Role:      "视觉理解",
		HoldLease: true,
		Silent:    true,
		Messages:  []Message{{Role: "user", Content: "描述这张图"}},
	})
	if err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if got := StringOf(reply.Message.Content); got != "一张白发猫耳少女的立绘" {
		t.Fatalf("Reply.Message.Content = %q，期望正文被回填", got)
	}
	if reply.Message.Role != "assistant" {
		t.Fatalf("Reply.Message.Role = %q，期望 assistant", reply.Message.Role)
	}
}

func TestNativeReplyKeepsToolMessage(t *testing.T) {
	calls := []ToolCall{{ID: "call_1", Type: "function", Function: ToolFunction{Name: "read", Arguments: "{}"}}}
	SetNativeChat(func(_ context.Context, _ StreamRequest, _ func(kind, text string)) (Reply, error) {
		return Reply{
			Text:      "",
			ToolCalls: calls,
			Message:   Message{Role: "assistant", Content: "", ToolCalls: calls},
		}, nil
	})
	defer SetNativeChat(nil)

	reply, err := Stream(context.Background(), StreamRequest{
		Model:     "primary_reasoning",
		Role:      "工具",
		HoldLease: true,
		Silent:    true,
		Messages:  []Message{{Role: "user", Content: "读文件"}},
	})
	if err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if len(reply.Message.ToolCalls) != 1 {
		t.Fatalf("工具调用丢失: %+v", reply.Message)
	}
}
