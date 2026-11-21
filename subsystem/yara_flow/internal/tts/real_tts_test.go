package tts

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 真实 TTS 集成用例：默认跳过，设置下面的环境变量后才跑。
//
//	YARAFLOW_TTS_E2E_URL / YARAFLOW_TTS_E2E_REF / YARAFLOW_TTS_E2E_PROMPT
//	YARAFLOW_TTS_E2E_PROMPT_LANG（可选，默认 ja）
func realTTSProvider(t *testing.T) Provider {
	t.Helper()
	baseURL := strings.TrimSpace(os.Getenv("YARAFLOW_TTS_E2E_URL"))
	ref := strings.TrimSpace(os.Getenv("YARAFLOW_TTS_E2E_REF"))
	probe := strings.TrimSpace(os.Getenv("YARAFLOW_TTS_E2E_PROMPT"))
	if baseURL == "" || ref == "" || probe == "" {
		t.Skip("未设置 YARAFLOW_TTS_E2E_URL/REF/PROMPT，跳过真实 TTS 用例")
	}
	promptLang := strings.TrimSpace(os.Getenv("YARAFLOW_TTS_E2E_PROMPT_LANG"))
	if promptLang == "" {
		promptLang = "ja"
	}
	cacheDir := os.Getenv("YARAFLOW_TTS_E2E_CACHE")
	if cacheDir == "" {
		cacheDir = t.TempDir()
	} else {
		cacheDir = filepath.Join(cacheDir, fmt.Sprintf("e2e-%d", time.Now().UnixNano()))
	}
	provider, err := NewProvider(Config{
		Enabled:      true,
		Provider:     "local",
		BaseURL:      baseURL,
		TimeoutSec:   60,
		RefAudioPath: ref,
		PromptText:   probe,
		PromptLang:   promptLang,
		Speed:        1,
		CacheDir:     cacheDir,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return provider
}

func TestRealTTSDiskCacheAndWAVFormat(t *testing.T) {
	provider := realTTSProvider(t)
	ctx := context.Background()
	text := "おはようございます。今日もいい天気ですね。"

	started := time.Now()
	first, err := provider.Synthesize(ctx, Request{Text: text, Language: "ja", Speed: 1})
	if err != nil {
		t.Fatalf("first synth: %v", err)
	}
	firstDur := time.Since(started)
	secondStart := time.Now()
	second, err := provider.Synthesize(ctx, Request{Text: text, Language: "ja", Speed: 1})
	if err != nil {
		t.Fatalf("second synth: %v", err)
	}
	secondDur := time.Since(secondStart)
	thirdStart := time.Now()
	if _, err := provider.Synthesize(ctx, Request{Text: text, Language: "ja", Speed: 1}); err != nil {
		t.Fatalf("third synth: %v", err)
	}
	thirdDur := time.Since(thirdStart)
	if secondDur > 500*time.Millisecond || thirdDur > 500*time.Millisecond {
		t.Fatalf("cache miss: first=%s second=%s third=%s", firstDur, secondDur, thirdDur)
	}
	if string(first.Audio) != string(second.Audio) {
		t.Fatal("cache returned different audio")
	}
	sampleRate, channels, bits, err := wavFormat(first.Audio)
	if err != nil {
		t.Fatalf("wav format: %v", err)
	}
	if sampleRate != 32000 || channels != 1 || bits != 16 {
		t.Fatalf("wav = %dHz/%dch/%dbit, want 32000/1/16", sampleRate, channels, bits)
	}
	if len(first.Audio) < 16000 {
		t.Fatalf("audio too small: %d bytes", len(first.Audio))
	}
	t.Logf("cache timings first=%s second=%s third=%s, wav=%dHz/%dch/%dbit/%dbytes",
		firstDur, secondDur, thirdDur, sampleRate, channels, bits, len(first.Audio))
}

func TestRealTTSSerializesRequests(t *testing.T) {
	provider := realTTSProvider(t)
	ctx := context.Background()
	warm := "ウォームアップです。"
	if _, err := provider.Synthesize(ctx, Request{Text: warm, Language: "ja", Speed: 1}); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	baselineText := fmt.Sprintf("基準の文です。%d", time.Now().UnixNano())
	started := time.Now()
	if _, err := provider.Synthesize(ctx, Request{Text: baselineText, Language: "ja", Speed: 1}); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	single := time.Since(started)

	a := fmt.Sprintf("並行の文Aです。%d", time.Now().UnixNano())
	b := fmt.Sprintf("並行の文Bです。%d", time.Now().UnixNano())
	var wg sync.WaitGroup
	started = time.Now()
	wg.Add(2)
	errs := make(chan error, 2)
	go func() {
		defer wg.Done()
		_, err := provider.Synthesize(ctx, Request{Text: a, Language: "ja", Speed: 1})
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, err := provider.Synthesize(ctx, Request{Text: b, Language: "ja", Speed: 1})
		errs <- err
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent synth: %v", err)
		}
	}
	total := time.Since(started)
	if total < single*3/2 {
		t.Fatalf("requests overlapped: single=%s two=%s", single, total)
	}
	t.Logf("serial timings single=%s two_concurrent=%s", single, total)
}

func wavFormat(data []byte) (sampleRate, channels, bits int, err error) {
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0, 0, 0, fmt.Errorf("不是 WAV 数据")
	}
	channels = int(binary.LittleEndian.Uint16(data[22:24]))
	sampleRate = int(binary.LittleEndian.Uint32(data[24:28]))
	bits = int(binary.LittleEndian.Uint16(data[34:36]))
	return sampleRate, channels, bits, nil
}
