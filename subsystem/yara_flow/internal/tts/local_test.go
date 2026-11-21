package tts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testWAV() []byte {
	return append([]byte("RIFF\x00\x00\x00\x00WAVE"), []byte("fake-pcm-data")...)
}

func TestLocalHTTPProbeAndSynthesize(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi.json":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"openapi":"3.0"}`))
		case "/tts":
			if r.Method != http.MethodPost {
				t.Errorf("tts method = %s", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode payload: %v", err)
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(testWAV())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	provider, err := NewProvider(Config{
		Enabled:      true,
		Provider:     "local",
		BaseURL:      server.URL,
		CacheDir:     t.TempDir(),
		RefAudioPath: writeTestRef(t),
		PromptText:   "参考文本",
		PromptLang:   "zh",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	result, err := provider.Synthesize(context.Background(), Request{
		Text:     "你好，世界",
		Language: "zh",
		Speed:    1.0,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if string(result.Audio) != string(testWAV()) || result.Format != "wav" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if got["text"] != "你好，世界" || got["text_lang"] != "zh" {
		t.Fatalf("unexpected payload: %+v", got)
	}
	if _, ok := got["speed_factor"]; !ok {
		t.Fatalf("payload missing speed_factor: %+v", got)
	}
	if _, ok := got["speed"]; ok {
		t.Fatalf("payload should use speed_factor, not speed: %+v", got)
	}
	if got["prompt_text"] != "参考文本" || got["prompt_lang"] != "zh" {
		t.Fatalf("prompt fields missing: %+v", got)
	}
	if got["ref_audio_path"] == "" {
		t.Fatalf("payload missing ref_audio_path: %+v", got)
	}
	if got["streaming_mode"] != false {
		t.Fatalf("streaming_mode = %v, want false", got["streaming_mode"])
	}
}

func TestLocalHTTP400UsesMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"参考音频不存在"}`))
	}))
	defer server.Close()

	provider, err := NewProvider(Config{Enabled: true, Provider: "local", BaseURL: server.URL, CacheDir: t.TempDir(), RefAudioPath: writeTestRef(t)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Synthesize(context.Background(), Request{Text: "测试", Language: "zh"})
	if err == nil || !strings.Contains(err.Error(), "参考音频不存在") {
		t.Fatalf("error should carry message, got %v", err)
	}
}

func TestLocalHTTPNotReadyFailsFast(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	provider, err := NewProvider(Config{
		Enabled: true, Provider: "local", BaseURL: url,
		CacheDir: t.TempDir(), ProbeTimeoutSec: 1, RefAudioPath: writeTestRef(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = provider.Synthesize(context.Background(), Request{Text: "测试", Language: "zh"})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("error = %v, want ErrNotReady", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("not-ready probe took %s, should fail fast", elapsed)
	}
}

func TestLocalHTTPDiskCache(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(testWAV())
	}))
	ref := filepath.Join(t.TempDir(), "ref.wav")
	if err := os.WriteFile(ref, []byte("reference-voice"), 0o644); err != nil {
		t.Fatal(err)
	}
	provider, err := NewProvider(Config{
		Enabled: true, Provider: "local", BaseURL: server.URL,
		CacheDir: t.TempDir(), RefAudioPath: ref, PromptText: "p", PromptLang: "zh",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Text: "缓存文本", Language: "zh", Speed: 1}
	if _, err := provider.Synthesize(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if _, err := provider.Synthesize(context.Background(), req); err != nil {
		t.Fatalf("cache hit should not need server: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("synthesis calls = %d, want 1", calls)
	}
}

func TestSanitizeTextRemovesEmoji(t *testing.T) {
	got, removed := SanitizeText("你好😊，今天过得怎么样？")
	if got != "你好，今天过得怎么样？" || removed != 1 {
		t.Fatalf("got %q removed=%d", got, removed)
	}
	if got, removed := SanitizeText("😊😊"); got != "" || removed != 2 {
		t.Fatalf("emoji-only got %q removed=%d", got, removed)
	}
}

func writeTestRef(t *testing.T) string {
	t.Helper()
	ref := filepath.Join(t.TempDir(), "ref.wav")
	if err := os.WriteFile(ref, []byte("reference-voice"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ref
}

// Warmup 必须和正式合成一样携带 ref_audio_path，否则本地引擎会直接 400。
func TestLocalHTTPWarmupUsesReference(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi.json":
			w.WriteHeader(http.StatusOK)
		case "/tts":
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode payload: %v", err)
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(testWAV())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ref := writeTestRef(t)
	provider, err := NewProvider(Config{
		Enabled: true, Provider: "local", BaseURL: server.URL,
		CacheDir: t.TempDir(), WarmupLanguage: "ja", WarmupText: "こんにちは。",
	})
	if err != nil {
		t.Fatal(err)
	}
	voiceWarmer, ok := provider.(VoiceWarmer)
	if !ok {
		t.Fatal("local provider should implement VoiceWarmer")
	}
	if err := voiceWarmer.WarmupWith(context.Background(), Request{
		Language: "ja", RefAudioPath: ref, PromptText: "みなさん、こんにちは。", PromptLang: "ja",
	}); err != nil {
		t.Fatalf("WarmupWith: %v", err)
	}
	if got["ref_audio_path"] != ref {
		t.Fatalf("warmup payload ref_audio_path = %v, want %s", got["ref_audio_path"], ref)
	}
	if got["text_lang"] != "ja" || got["text"] != "こんにちは。" {
		t.Fatalf("warmup payload language/text = %v/%v", got["text_lang"], got["text"])
	}
}

// 没有参考音频时预热要立刻给出配置错误，而不是等 90 秒或打成 HTTP 400。
func TestLocalHTTPWarmupMissingReferenceFailsFast(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	provider, err := NewProvider(Config{
		Enabled: true, Provider: "local", BaseURL: server.URL,
		CacheDir: t.TempDir(), WarmupLanguage: "zh",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = provider.(Warmer).Warmup(context.Background())
	if !errors.Is(err, ErrVoiceNotConfigured) {
		t.Fatalf("error = %v, want ErrVoiceNotConfigured", err)
	}
	if calls != 0 {
		t.Fatalf("warmup should fail before any HTTP request, calls=%d", calls)
	}
}
