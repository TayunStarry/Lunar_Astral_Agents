package psyche

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

func TestParseSummaryJSON(t *testing.T) {
	raw := "```json\n{\"summary\":\"我看了这个视频，感觉挺有意思。\",\"feeling\":\"有点想再看一遍。\",\"tags\":[\"动画\",\"搞笑\"],\"key_points\":[\"讲了一个小故事\",\"结尾有点反转\"]}\n```"
	got, ok := parseSummaryJSON(raw)
	if !ok {
		t.Fatal("parseSummaryJSON returned false")
	}
	if got.Summary == "" || got.Feeling == "" || len(got.Tags) != 2 || len(got.KeyPoints) != 2 {
		t.Fatalf("unexpected summary: %+v", got)
	}

	if _, ok := parseSummaryJSON("完全不是 JSON"); ok {
		t.Fatal("invalid JSON should fail")
	}
}

type captureLLM struct {
	last []llm.ChatMessage
}

func (c *captureLLM) Chat(_ []llm.ChatMessage) (string, error) {
	return `{"summary":"我看了这个 B 站视频。","feeling":"还行。","tags":[]}`, nil
}

func (c *captureLLM) ChatEx(msgs []llm.ChatMessage) (*llm.ChatResponse, error) {
	c.last = msgs
	s, _ := c.Chat(nil)
	return &llm.ChatResponse{Content: s}, nil
}

func TestSummaryPromptSaysVideoNotArticle(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	c := &captureLLM{}
	s := NewSummarizer(c)
	_, _, err := s.Summarize(nil, &VideoInfo{Title: "测试视频", OwnerName: "UP", Duration: 60}, nil, nil, "", SelfCard{}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.last) < 2 {
		t.Fatalf("expected system+user messages, got %d", len(c.last))
	}
	sys := c.last[0].Content
	user := c.last[1].Content
	if !strings.Contains(sys, "B 站视频") || !strings.Contains(sys, "不是文章") {
		t.Fatalf("system prompt must clarify video vs article: %s", sys)
	}
	if !strings.Contains(sys, "没有真正播放画面") {
		t.Fatalf("system prompt must state it did not play the video: %s", sys)
	}
	if !strings.Contains(user, "B 站视频资料") {
		t.Fatalf("user prompt missing video label: %s", user)
	}
}

func TestCleanText(t *testing.T) {
	got := cleanText("a\x00b\n\nc\t d", 100)
	if got != "ab c d" {
		t.Fatalf("cleanText = %q, want %q", got, "ab c d")
	}
	got = cleanText("一二三四五", 3)
	if got != "一二三…" {
		t.Fatalf("cleanText truncate = %q", got)
	}
}
