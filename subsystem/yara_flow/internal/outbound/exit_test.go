package outbound

import (
	"errors"
	"strings"
	"testing"

	"YaraFlow/internal/platform"
)

// textDriver 只实现文本发送；其余方法由内嵌接口占位（测试里不会被调用）。
type textDriver struct {
	platform.PlatformDriver
	sent []platform.Message
	err  error
}

func (d *textDriver) Name() string { return "fake" }

func (d *textDriver) SendMessage(msg platform.Message) error {
	d.sent = append(d.sent, msg)
	return d.err
}

// voiceDriver 在文本驱动之上补语音发送。
type voiceDriver struct {
	textDriver
	voiceCalls []string
}

func (d *voiceDriver) SendVoiceMessage(groupID string, audioPath string) (platform.VoiceSendResult, error) {
	d.voiceCalls = append(d.voiceCalls, groupID+"|"+audioPath)
	return platform.VoiceSendResult{Status: platform.VoiceSendOK}, nil
}

func TestSendFillsPlatformAndSender(t *testing.T) {
	d := &textDriver{}
	if err := New(d).Send(platform.Message{GroupID: "g1", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(d.sent) != 1 {
		t.Fatalf("应发送一次，实际 %d", len(d.sent))
	}
	if d.sent[0].Platform != "fake" || d.sent[0].SenderID != "lunar" {
		t.Fatalf("应补齐平台与发送者: %+v", d.sent[0])
	}
}

func TestSendKeepsExplicitFields(t *testing.T) {
	d := &textDriver{}
	_ = New(d).Send(platform.Message{Platform: "qq", SenderID: "bot", GroupID: "g1", Content: "hi"})
	if d.sent[0].Platform != "qq" || d.sent[0].SenderID != "bot" {
		t.Fatalf("显式字段不应被覆盖: %+v", d.sent[0])
	}
}

func TestSendAllowsPrivateWithUserID(t *testing.T) {
	d := &textDriver{}
	if err := New(d).Send(platform.Message{ToUserID: "u1", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(d.sent) != 1 || d.sent[0].GroupID != "" || d.sent[0].ToUserID != "u1" {
		t.Fatalf("私聊消息应按 user_id 透传给驱动: %+v", d.sent)
	}
}

func TestSendRejectsMissingRecipient(t *testing.T) {
	if err := New(&textDriver{}).Send(platform.Message{Content: "hi"}); err == nil {
		t.Fatal("既没有 group_id 也没有 user_id 时必须报错，不能发到不确定的地方")
	}
}

func TestSendPropagatesError(t *testing.T) {
	d := &textDriver{err: errors.New("适配器断线")}
	if err := New(d).Send(platform.Message{GroupID: "g1", Content: "hi"}); err == nil {
		t.Fatal("驱动错误应向上传播")
	}
}

func TestNilDriverRejected(t *testing.T) {
	if err := New(nil).Send(platform.Message{Content: "hi"}); err == nil {
		t.Fatal("空驱动应返回错误")
	}
	if _, err := New(nil).SendVoice("g1", "a.wav"); err == nil {
		t.Fatal("空驱动发语音应返回错误")
	}
}

func TestSendVoiceDelegates(t *testing.T) {
	d := &voiceDriver{}
	if _, err := New(d).SendVoice("g1", "a.wav"); err != nil {
		t.Fatal(err)
	}
	if len(d.voiceCalls) != 1 || d.voiceCalls[0] != "g1|a.wav" {
		t.Fatalf("语音调用未透传: %v", d.voiceCalls)
	}
}

func TestSplitTextKeepsWithinLimit(t *testing.T) {
	short := "短消息"
	if got := splitText(short, maxTextRunes); len(got) != 1 || got[0] != short {
		t.Fatalf("短文本不应切段: %v", got)
	}

	// 带句末标点的长文本：按标点切，拼接后与原文一致。
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		sb.WriteString(strings.Repeat("字", 49) + "。")
	}
	original := sb.String()
	parts := splitText(original, maxTextRunes)
	if len(parts) < 2 {
		t.Fatalf("超长文本应切段，实际 %d 段", len(parts))
	}
	for _, p := range parts {
		if len([]rune(p)) > maxTextRunes {
			t.Fatalf("切段超过上限: %d", len([]rune(p)))
		}
	}
	if strings.Join(parts, "") != original {
		t.Fatal("切段不应丢字")
	}

	// 没有任何标点：硬切，仍然不超上限、不丢字。
	plain := strings.Repeat("字", maxTextRunes*2+100)
	hard := splitText(plain, maxTextRunes)
	if strings.Join(hard, "") != plain {
		t.Fatal("硬切不应丢字")
	}
	for _, p := range hard {
		if len([]rune(p)) > maxTextRunes {
			t.Fatalf("硬切超过上限: %d", len([]rune(p)))
		}
	}
}

func TestSendChunksLongText(t *testing.T) {
	d := &textDriver{}
	long := strings.Repeat("字", maxTextRunes+500)
	if err := New(d).Send(platform.Message{GroupID: "g1", Content: long}); err != nil {
		t.Fatal(err)
	}
	if len(d.sent) != 2 {
		t.Fatalf("超长文本应分两条发送，实际 %d", len(d.sent))
	}
	for _, m := range d.sent {
		if len([]rune(m.Content)) > maxTextRunes {
			t.Fatalf("单条超过上限: %d", len([]rune(m.Content)))
		}
		if m.GroupID != "g1" || m.SenderID != "lunar" {
			t.Fatalf("切段后字段应保留: %+v", m)
		}
	}
}

func TestSendVoiceUnsupported(t *testing.T) {
	_, err := New(&textDriver{}).SendVoice("g1", "a.wav")
	if err == nil || !strings.Contains(err.Error(), "不支持语音") {
		t.Fatalf("不支持语音时应明确报错，实际 %v", err)
	}
}
