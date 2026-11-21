package reply

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

func newPrefixTestGenerator(nickname string, aliases ...string) *ReplyGenerator {
	return &ReplyGenerator{config: &config.Config{Bot: config.BotConfig{
		Nickname:    nickname,
		Aliases:     aliases,
		MaxReplyLen: 200,
	}}}
}

func TestProcessReplyStripsSelfNamePrefixOnly(t *testing.T) {
	const name = "测试小灰"
	rg := newPrefixTestGenerator(name, "阿灰")

	cases := []struct {
		in   string
		want string
	}{
		{name + "：你好", "你好"},
		{name + ": 你好", "你好"},
		{"  \n" + name + "：你好", "你好"},
		{"老师：我谢谢你啊", "老师：我谢谢你啊"},
		{"老板：这个月奖金没了", "老板：这个月奖金没了"},
		{"我想说的是" + name + "：你好", "我想说的是" + name + "：你好"},
		{name + "：" + name + "：你好", name + "：你好"},
		{name + "：", ""},
		{"阿灰：你好", "阿灰：你好"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := rg.processReply(c.in); got != c.want {
				t.Errorf("processReply(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestTruncateRunesKeepsTailNumbers(t *testing.T) {
	text := strings.Repeat("前面的话", 120) + "价格1年6088元（1个月599元）"
	got := truncateRunes(text, 30)
	if !strings.Contains(got, "6088") || !strings.Contains(got, "599") {
		t.Errorf("截断应保留结尾价格数字，实际: %q", got)
	}
}
func TestReplyThoughtRefersToCurrentMessageIDWithoutTruncating(t *testing.T) {
	rg := newPrefixTestGenerator("测试小灰")
	content := "[图片：豆包专业版1年套餐，价格1年6088元（1个月599元）]"
	msg := &platform.ProcessedMessage{
		Content: content,
		OriginalMessage: platform.Message{
			SenderName: "千梦冰",
		},
	}
	msgs := []llm.ChatMessage{
		{Role: "user", Content: "[m15] 20:42:46, 欧欧的鲸鲸: 价格怎么样"},
		{Role: "user", Content: "[m16, 回复m3] 20:42:55, 千梦冰: " + content},
	}
	got := rg.buildReplyThought(&types.DecisionResult{}, msg, msgs)
	if !strings.Contains(got, "m16") {
		t.Errorf("当前消息应在聊天记录里按 m16 引用: %q", got)
	}
	// 正文现在必须整段交给模型（只给编号会让弱模型去抄引用段），但不能被截断：
	// 结尾的价格数字是最容易被截掉的部分，两个都要在。
	if !strings.Contains(got, "6088") || !strings.Contains(got, "599") {
		t.Errorf("当前消息正文应完整带进提示（含结尾价格数字）: %q", got)
	}
}
