package processor

import (
	"strings"
	"testing"

	"YaraFlow/internal/processor/types"
)

func TestReplaceImagePlaceholders_ReplyMessage_QuotedFirst(t *testing.T) {
	bot := &ChatBot{}
	// 场景：用户回复图片消息并附带一张新图。引用原文里的 [图片] 先出现，
	// 但它是被回复消息的图，不属于本消息；本消息真正的图占位符在末尾。
	// 修复前会替换引用的 [图片]，导致末尾 [图片] 始终拿不到描述。
	content := "[回复 语瞳（你）：[图片]，说：] @语瞳  不够好，还不如[图片]"
	results := []types.ToolResult{{ToolName: "vision", Result: "这是用户新发的图片描述"}}

	out, descs := bot.replaceImagePlaceholders(content, results)

	if !strings.Contains(out, "[图片：这是用户新发的图片描述]") {
		t.Fatalf("末尾正文图片未被替换: %s", out)
	}
	if strings.HasPrefix(out, "[回复 语瞳（你）：[图片：") {
		t.Fatalf("引用的图片被错误替换: %s", out)
	}
	if len(descs) != 1 {
		t.Fatalf("descriptions 数量 = %d, 期望 1", len(descs))
	}
}

func TestReplaceImagePlaceholders_NormalMessage(t *testing.T) {
	bot := &ChatBot{}
	content := "看这张[图片]，还有这张[图片]"
	results := []types.ToolResult{
		{ToolName: "vision", Result: "描述A"},
		{ToolName: "vision", Result: "描述B"},
	}

	out, _ := bot.replaceImagePlaceholders(content, results)

	want := "看这张[图片：描述A]，还有这张[图片：描述B]"
	if out != want {
		t.Fatalf("普通消息替换结果 = %q, 期望 %q", out, want)
	}
}

func TestReplaceImagePlaceholders_ReplyMultiImages(t *testing.T) {
	bot := &ChatBot{}
	// 回复 + 本消息两张图，只应替换末尾两张，引用里的 [图片] 不动
	content := "[回复 语瞳（你）：[图片]，说：] 再看这两张[图片]和[图片]"
	results := []types.ToolResult{
		{ToolName: "vision", Result: "描述1"},
		{ToolName: "vision", Result: "描述2"},
	}

	out, _ := bot.replaceImagePlaceholders(content, results)

	if !strings.HasPrefix(out, "[回复 语瞳（你）：[图片]，说：] 再看这两张[图片：描述1]和[图片：描述2]") {
		t.Fatalf("多图回复替换结果异常: %s", out)
	}
}

func TestReplaceImagePlaceholders_NoVision(t *testing.T) {
	bot := &ChatBot{}
	content := "[图片]"
	out, descs := bot.replaceImagePlaceholders(content, nil)
	if out != "[图片]" || len(descs) != 0 {
		t.Fatalf("无视觉结果时不应改动: %q %v", out, descs)
	}
}
