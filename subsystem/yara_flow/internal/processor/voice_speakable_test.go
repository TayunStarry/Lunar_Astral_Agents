package processor

import (
	"context"
	"errors"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/processor/types"
)

func TestVoiceSpeakableRules(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"括号动作", "（叹气）好呀", "好呀"},
		{"半角括号动作", "(笑)好呀", "好呀"},
		{"裸链接", "看看这个 https://example.com/a 挺有意思", "看看这个 挺有意思"},
		{"markdown 链接保留文字", "看[这里](https://example.com)就行", "看这里就行"},
		{"代码块整段丢弃", "先跑这段 ```fmt.Println(\"hi\")``` 然后再说", "先跑这段 然后再说"},
		{"行内代码整段丢弃", "用 `go test` 跑一下", "用 跑一下"},
		// 只去 Markdown 符号，「强调」是正文，不能连字一起删。
		{"markdown 强调", "**强调**要睡觉了", "强调要睡觉了"},
		{"长括号正文保留", "（这句话有点长，还带标点）", "（这句话有点长，还带标点）"},
		{"短括号含标点保留", "（真的？）好吧", "（真的？）好吧"},
		{"纯台词原样", "哥哥晚安", "哥哥晚安"},
		{"emoji", "晚安😴🌙", "晚安"},
		{"颜文字", "好耶^_^", "好耶"},
		{"HTML 标签", "<b>你好</b>", "你好"},
		{"标题符号", "## 今天的事\n> 记得吃饭", "今天的事 记得吃饭"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := voiceSpeakable(tc.in); got != tc.want {
				t.Fatalf("voiceSpeakable(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// 清洗后整段为空时不应合成空串，也不应把空文本记进历史。
func TestVoiceSpeakableSkipsUnreadableSegment(t *testing.T) {
	speech := &fakeSpeech{}
	v := &voiceOutput{provider: speech, config: config.TTSConfig{}, defaultLanguage: "zh"}
	_, _, _, err := v.Synthesize(context.Background(), "😊😊 https://example.com", &types.VoiceRequest{
		Requested: true,
		Language:  "zh",
	})
	if !errors.Is(err, errVoiceUnreadable) {
		t.Fatalf("err = %v, want errVoiceUnreadable", err)
	}
	if len(speech.requests) != 0 {
		t.Fatalf("不可朗读的段落不应送去合成: %+v", speech.requests)
	}
	if reason := voiceFallbackReason(err); reason != "not_speakable" {
		t.Fatalf("reason = %s, want not_speakable", reason)
	}
}

// MessageText 必须与实际送去合成的那句一致（清洗后的文本）。
func TestVoiceSpeakableMessageTextMatchesSpoken(t *testing.T) {
	speech := &fakeSpeech{}
	v := &voiceOutput{provider: speech, config: config.TTSConfig{}, defaultLanguage: "zh"}
	result, err := v.SynthesizeProgressive(context.Background(),
		"（叹气）**好呀** https://example.com", &types.VoiceRequest{Requested: true, Language: "zh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 1 || speech.requests[0].Text != "好呀" {
		t.Fatalf("合成文本 = %+v, want 好呀", speech.requests)
	}
	if result.MessageText != "[语音：好呀]" {
		t.Fatalf("MessageText = %q, want %q", result.MessageText, "[语音：好呀]")
	}
}
