//go:build live

package processor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/tts"
	"YaraFlow/internal/webui"
)

// TestLiveVoiceReplyStoresJapaneseVoiceMessage 用真实本地 GPT-SoVITS 跑一条日语语音回复，
// 验证落库内容、SSE voice_chunk/reply 内容都是 [语音：...]，且不再包含原文。
func TestLiveVoiceReplyStoresJapaneseVoiceMessage(t *testing.T) {
	cfg := privateTestConfig()
	cfg.LocalChat.MaxRounds = 4

	originalApp := config.AppConfig
	t.Cleanup(func() {
		config.AppConfig = originalApp
		tts.SetDefaultVoices(nil)
	})

	ref, err := filepath.Abs(filepath.Join("..", "..", "models", "TTS", "voices", "ja", "ja_neutral", "ref.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ref); err != nil {
		t.Fatalf("ref audio missing: %v", err)
	}
	tts.SetDefaultVoices([]tts.VoiceProfile{{
		Name: "ja_neutral", Language: "ja", RefAudioPath: ref,
		PromptText: "みなさん、こんにちは、はじめまして。", PromptLang: "ja", Speed: 1,
	}})
	config.AppConfig = config.Config{
		Bot:       cfg.Bot,
		LocalChat: cfg.LocalChat,
		TTS: config.TTSConfig{
			Enabled: true, Provider: "local", BaseURL: "http://127.0.0.1:9880",
			TimeoutSec: 120, Speed: 1, DefaultLanguage: "ja",
			VoiceMap: map[string]config.TTSVoiceBinding{
				"ja": {Voice: "ja_neutral", Enabled: true},
			},
		},
	}

	if err := storage.Init(filepath.Join(t.TempDir(), "live_voice_reply.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)

	provider, err := tts.NewProvider(tts.Config{
		Enabled: true, Provider: "local", BaseURL: "http://127.0.0.1:9880",
		TimeoutSec: 120, Speed: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	smoke, smokeErr := provider.Synthesize(context.Background(), tts.Request{
		Text: "こんにちは", Language: "ja", Speed: 1,
		RefAudioPath: ref, PromptText: "みなさん、こんにちは、はじめまして。", PromptLang: "ja",
	})
	if smokeErr != nil {
		t.Fatalf("provider smoke failed: %v", smokeErr)
	}
	t.Logf("provider smoke ok: bytes=%d format=%s", len(smoke.Audio), smoke.Format)

	fakeLLM := &fakePrivateLLM{responses: []*llm.ToolCallResponse{
		toolCallResponse("call_voice", "send_voice", `{"language":"ja"}`),
		{Content: "你好，今天过得怎么样？"},
	}}
	bot := newPrivateTestBot(t, cfg, fakeLLM)
	bot.voiceOutput = &voiceOutput{
		provider:         provider,
		translator:       &fakeTranslator{result: "こんにちは、今日はどうですか？"},
		config:           config.TTSConfig{Speed: 1},
		defaultLanguage:  "ja",
		translateTimeout: 5 * time.Second,
	}
	session := newPrivateTestSession(cfg, bot)
	defer session.Close()

	var mu sync.Mutex
	var events []webui.LocalChatEvent
	session.mu.Lock()
	session.events = func(event webui.LocalChatEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}
	session.mu.Unlock()

	started := time.Now()
	result := session.Submit(context.Background(), newPrivateTestInput("用日语语音回复我"))
	if result.Err != nil {
		t.Fatalf("Submit error: %v", result.Err)
	}
	for _, att := range result.Attachments {
		if att.Kind == "audio" && att.MediaID != "" {
			mediaID := att.MediaID
			t.Cleanup(func() {
				_ = os.Remove(filepath.Join(localChatMediaDir, mediaID))
				_ = os.Remove(filepath.Join(localChatMediaDir, mediaID+".json"))
			})
		}
	}

	const want = "[语音：こんにちは、今日はどうですか？]"
	if result.Reply != want {
		t.Fatalf("reply = %q, want %q", result.Reply, want)
	}
	if strings.Contains(result.Reply, "今天过得怎么样") {
		t.Fatalf("original text leaked: %q", result.Reply)
	}

	records, err := storage.GetLocalChatHistory("local", session.sessionID(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var out *storage.MessageRecord
	for i := range records {
		if records[i].Direction == "out" {
			out = &records[i]
		}
	}
	if out == nil {
		t.Fatal("outbound message not persisted")
	}
	if out.Content != want {
		t.Fatalf("persisted content = %q, want %q", out.Content, want)
	}
	if len(out.ImageURLs) == 0 {
		t.Fatal("audio attachment not persisted")
	}

	mu.Lock()
	captured := append([]webui.LocalChatEvent{}, events...)
	mu.Unlock()
	var chunks, replies []webui.LocalChatEvent
	for _, event := range captured {
		switch event.Type {
		case "voice_chunk":
			chunks = append(chunks, event)
		case "reply":
			replies = append(replies, event)
		}
	}
	if len(chunks) == 0 {
		t.Fatal("no voice_chunk events")
	}
	for _, event := range chunks {
		if event.Reply != want {
			t.Fatalf("voice_chunk reply = %q, want %q", event.Reply, want)
		}
	}
	if len(replies) == 0 || replies[len(replies)-1].Reply != want {
		t.Fatalf("reply event = %+v", replies)
	}

	var bytes int
	for _, att := range result.Attachments {
		if att.Kind != "audio" {
			continue
		}
		path := filepath.Join(localChatMediaDir, att.MediaID)
		if info, err := os.Stat(path); err == nil {
			bytes += int(info.Size())
		}
	}
	t.Logf("live voice reply: reply=%q chunks=%d reply_events=%d audio_bytes=%d elapsed=%s stored_urls=%v",
		result.Reply, len(chunks), len(replies), bytes, time.Since(started), out.ImageURLs)
}
