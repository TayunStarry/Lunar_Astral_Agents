package processor

import (
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/platform"
)

func newMentionProcessor(botQQ string) *MessageProcessor {
	return NewMessageProcessor(&config.Config{
		Bot: config.BotConfig{QQ: botQQ, Nickname: "语瞳", Aliases: []string{"瞳瞳"}},
	}, nil)
}

// @别人不能被判成 @自己：结构化 at 的目标不是 bot QQ 时 IsAtMe 必须为 false。
func TestDetectAtMentions_AtOtherIsNotAtMe(t *testing.T) {
	p := newMentionProcessor("10000001")
	result := &platform.ProcessedMessage{}
	p.detectAtMentions(platform.Message{
		Content: "@张三 你好",
		AtUsers: []string{"3574679280"},
	}, result)

	if result.IsAtMe {
		t.Fatal("@别人不应该被判成 @自己")
	}
}

// bot QQ 未配置时，空 at ID 不能和空 botQQ 比成同一个“人”。
func TestDetectAtMentions_EmptyIDsAreNeverMatch(t *testing.T) {
	p := newMentionProcessor("")
	result := &platform.ProcessedMessage{}
	p.detectAtMentions(platform.Message{
		Content: "@张三 你好",
		AtUsers: []string{""},
	}, result)

	if result.IsAtMe {
		t.Fatal("空 ID 不能被当成 bot 自己")
	}
	if len(result.MentionedUsers) != 0 {
		t.Fatalf("MentionedUsers 不应包含空 ID, got %v", result.MentionedUsers)
	}
}

func TestDetectAtMentions_AtSelf(t *testing.T) {
	p := newMentionProcessor("10000001")
	result := &platform.ProcessedMessage{}
	p.detectAtMentions(platform.Message{
		Content: "@语瞳 在吗",
		AtUsers: []string{"10000001"},
	}, result)

	if !result.IsAtMe {
		t.Fatal("@自己应被识别")
	}
	if len(result.MentionedUsers) != 1 || result.MentionedUsers[0] != "10000001" {
		t.Fatalf("MentionedUsers = %v, want [10000001]", result.MentionedUsers)
	}
}

// @全体成员包含 bot 自己，预处理里也必须算 @我（"被@必回复"才触发）。
func TestDetectAtMentions_AtAllCountsAsAtMe(t *testing.T) {
	p := newMentionProcessor("10000001")
	result := &platform.ProcessedMessage{}
	p.detectAtMentions(platform.Message{
		Content: "@all 组队来人",
		AtUsers: []string{"all"},
		IsAtAll: true,
	}, result)

	if !result.IsAtMe {
		t.Fatal("@全体成员应算作 @自己")
	}
}

// 空的昵称/别名不能让每条消息都变成“被提及”。
func TestDetectAtMentions_EmptyNicknameNeverMatches(t *testing.T) {
	p := NewMessageProcessor(&config.Config{
		Bot: config.BotConfig{QQ: "10000001", Nickname: "", Aliases: []string{"", " "}},
	}, nil)
	result := &platform.ProcessedMessage{}
	p.detectAtMentions(platform.Message{Content: "今天吃了吗"}, result)

	if result.IsMentioned {
		t.Fatal("空昵称/别名不应命中任何消息")
	}
}
