package reply

import (
	"strings"
	"testing"

	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

// send_voice 的结果只是投递方式说明，不能作为"查到的信息"回灌给回复器；
// 它若被当成台词，会出现"请控制在 40 字以内"这类命令句被念出来的事故。
func TestExtractToolResultsOnlyDropsSendVoice(t *testing.T) {
	rg := newTestReplyGenerator()

	onlyVoice := "—— 第1轮工具执行结果 ——\n· send_voice: 语音已就绪（中文），本轮回复将以语音投递。\n"
	if got := rg.extractToolResultsOnly(onlyVoice); got != "" {
		t.Fatalf("只有 send_voice 时不应生成参考信息，got=%q", got)
	}

	mixed := "—— 第1轮工具执行结果 ——\n· search_messages: 找到 2 条记录\n· send_voice: 语音已就绪（中文）\n"
	got := rg.extractToolResultsOnly(mixed)
	if strings.Contains(got, "send_voice") || strings.Contains(got, "语音已就绪") {
		t.Fatalf("参考信息里不应出现 send_voice 的确认语: %q", got)
	}
	if !strings.Contains(got, "找到 2 条记录") {
		t.Fatalf("其它工具结果应保留: %q", got)
	}
}

func newTestReplyGenerator() *ReplyGenerator {
	return &ReplyGenerator{}
}

// 目标消息带引用段：提示里要出现剥掉引用段后的正文，并且带"别原样念回去"的约束。
func TestBuildReplyThoughtTargetCarriesBody(t *testing.T) {
	rg := newTestReplyGenerator()
	chatMessages := []llm.ChatMessage{
		{Role: "system", Content: "人设"},
		{Role: "user", Content: "[m1] 18:37:38, 是芋圆吖: 夜神月和L，这画风一下就回去了"},
		{Role: "user", Content: "[m2] 18:38:45, RTL落尘: [回复 是芋圆吖：[回复消息]，说：夜神月和L，这画风一下就回去了] @是芋圆吖你的名字是什么"},
	}
	processedMsg := &platform.ProcessedMessage{Content: "@是芋圆吖"}
	decision := &types.DecisionResult{TargetMessageID: "m2", ReplyNeeded: true}

	got := rg.buildReplyThought(decision, processedMsg, chatMessages)

	if !strings.Contains(got, "@是芋圆吖你的名字是什么") {
		t.Fatalf("提示里应带目标消息正文，实际: %q", got)
	}
	if strings.Contains(got, "说：夜神月和L") {
		t.Fatalf("提示里不应带引用段原文，实际: %q", got)
	}
	if !strings.Contains(got, "别原样念回去") {
		t.Fatalf("提示里应有不许复述的约束，实际: %q", got)
	}
}

// 嵌套引用要逐层剥干净，只留正文。
func TestStripQuotePrefixNested(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{
			name: "嵌套引用",
			in:   "[回复 A：[回复 B：老话，说：] 真正的正文，说：] 后面的话",
			want: "后面的话",
		},
		{
			name: "连续引用段",
			in:   "[回复 A：旧话，说：][回复 B：更旧的话，说：] 正文",
			want: "正文",
		},
		{
			name: "半角冒号",
			in:   "[回复 A: 旧话, 说:] 正文",
			want: "正文",
		},
		{
			name: "引用段后的逗号说",
			in:   "[回复 语瞳（你）：我家里人啊，说：] ，说：@语瞳 那你的爸爸是谁？",
			want: "@语瞳 那你的爸爸是谁？",
		},
		{
			name: "空引用",
			in:   "[回复] 正文",
			want: "正文",
		},
		{
			name: "正文中间的方括号不能动",
			in:   "正文里有 [图片1] 这种标记",
			want: "正文里有 [图片1] 这种标记",
		},
	}
	for _, c := range cases {
		if got := stripQuotePrefix(c.in); got != c.want {
			t.Fatalf("%s: stripQuotePrefix(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// 整条都是引用时退回原文，不产出空正文。
func TestStripQuotePrefixFallsBackToOriginal(t *testing.T) {
	raw := "[回复 秋夜·将晓：[回复消息]，说：所以存了什么]"
	if got := stripQuotePrefix(raw); got != raw {
		t.Fatalf("剥完为空时应退回原文，实际: %q", got)
	}

	rg := newTestReplyGenerator()
	got := rg.buildReplyThought(&types.DecisionResult{TargetMessageID: "m1"}, &platform.ProcessedMessage{}, []llm.ChatMessage{
		{Role: "user", Content: "[m1] 18:38:00, 秋夜·将晓: " + raw},
	})
	if strings.TrimSpace(got) == "" || !strings.Contains(got, raw) {
		t.Fatalf("正文为空时提示不应是空串，实际: %q", got)
	}
}

// SceneReply 的指导文案不能再让模型"输出这句话本身"，必须明确不许复述。
func TestReplyGuideDoesNotAskToCopyLine(t *testing.T) {
	guide := expression.Guide(expression.GuideOptions{Scene: expression.SceneReply, Style: "简短"})
	if strings.Contains(guide, "这句话本身") {
		t.Fatalf("SceneReply 不应再出现「这句话本身」，实际: %q", guide)
	}
	if !strings.Contains(guide, "不要复述") {
		t.Fatalf("SceneReply 应明确不许复述，实际: %q", guide)
	}
}
