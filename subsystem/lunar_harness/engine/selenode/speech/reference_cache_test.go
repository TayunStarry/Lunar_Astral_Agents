package speech

// reference_cache_test.go 统一参考音频缓存：解码采样与 speaker embedding 存在同一个二进制文件里，
// 重启后仍能直接取回。

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	engineconfig "LunarSubsystem/LunarHarness/engine/config"
)

// withReferenceCacheDir 把缓存目录指向临时目录，并清空进程内副本。
func withReferenceCacheDir(t *testing.T) string {
	t.Helper()
	previous := engineconfig.LocalDir
	engineconfig.LocalDir = t.TempDir()
	resetReferenceCache(t)
	t.Cleanup(func() {
		resetReferenceCache(t)
		engineconfig.LocalDir = previous
	})
	return engineconfig.LocalDir
}

// resetReferenceCache 模拟进程重启：丢弃内存副本，下次访问重新读盘。
func resetReferenceCache(t *testing.T) {
	t.Helper()
	referenceCache.mu.Lock()
	referenceCache.loaded = false
	referenceCache.state = referenceCacheState{}
	referenceCache.mu.Unlock()
}

// buildTestWAV 生成一段 24kHz 单声道 PCM16 WAV。
func buildTestWAV(samples []int16) []byte {
	data := make([]byte, len(samples)*2)
	for i, v := range samples {
		binary.LittleEndian.PutUint16(data[i*2:], uint16(v))
	}
	var buf bytes.Buffer
	write := func(value any) { _ = binary.Write(&buf, binary.LittleEndian, value) }
	buf.WriteString("RIFF")
	write(uint32(36 + len(data)))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	write(uint32(16))
	write(uint16(1))
	write(uint16(1))
	write(uint32(SampleRate))
	write(uint32(SampleRate * 2))
	write(uint16(2))
	write(uint16(16))
	buf.WriteString("data")
	write(uint32(len(data)))
	buf.Write(data)
	return buf.Bytes()
}

// TestReferenceCachePersistsSamples 解码采样写入同一个缓存文件，重启后仍可取回。
func TestReferenceCachePersistsSamples(t *testing.T) {
	dir := withReferenceCacheDir(t)
	wav := buildTestWAV([]int16{0, 1000, -1000, 2000})

	samples, err := cachedRefSamples(wav)
	if err != nil {
		t.Fatalf("首次解码失败: %v", err)
	}
	if len(samples) == 0 {
		t.Fatal("解码结果为空")
	}

	path := filepath.Join(dir, "cache", "tts_reference.bin")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("缓存文件未落盘: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte(referenceCacheMagic)) {
		t.Fatalf("缓存文件不是二进制格式: %q", raw[:min(len(raw), 8)])
	}
	if bytes.Contains(raw, []byte(`"samples"`)) {
		t.Fatal("缓存文件仍是 JSON 文本")
	}

	resetReferenceCache(t)
	again, err := cachedRefSamples(wav)
	if err != nil {
		t.Fatalf("重启后读取失败: %v", err)
	}
	if len(again) != len(samples) {
		t.Fatalf("重启后采样长度不一致: %d != %d", len(again), len(samples))
	}
}

// TestReferenceCachePersistsSpeakerEmbedding speaker embedding 与采样共用同一个文件。
func TestReferenceCachePersistsSpeakerEmbedding(t *testing.T) {
	dir := withReferenceCacheDir(t)
	ref := []byte("reference-audio")
	key := speakerCacheKey("qwen-tts", ref)
	embedding := []float32{0.1, -0.2, 0.3, 0.4}

	if _, ok := lookupSpeakerEmbedding(key); ok {
		t.Fatal("首次查询不应命中")
	}
	storeSpeakerEmbedding(key, embedding)

	raw, err := os.ReadFile(filepath.Join(dir, "cache", "tts_reference.bin"))
	if err != nil {
		t.Fatalf("缓存文件未落盘: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte(referenceCacheMagic)) {
		t.Fatalf("缓存文件不是二进制格式: %q", raw[:min(len(raw), 8)])
	}

	resetReferenceCache(t)
	got, ok := lookupSpeakerEmbedding(key)
	if !ok {
		t.Fatal("重启后应命中 speaker 缓存")
	}
	if len(got) != len(embedding) {
		t.Fatalf("维度不一致: %d != %d", len(got), len(embedding))
	}
	for i := range got {
		if got[i] != embedding[i] {
			t.Fatalf("第 %d 维不一致: %v != %v", i, got[i], embedding[i])
		}
	}
}

// TestParseSpeakerEmbedding 原生返回的 embedding 能被还原。
func TestParseSpeakerEmbedding(t *testing.T) {
	raw := `{"samples_b64":"","speaker_embedding_b64":"` + encodePCM([]float32{1, 2, 3}) + `"}`
	values, ok := parseSpeakerEmbedding(raw)
	if !ok || len(values) != 3 || values[2] != 3 {
		t.Fatalf("解析失败: %v %v", values, ok)
	}
	if _, ok := parseSpeakerEmbedding(`{"speaker_embedding_b64":""}`); ok {
		t.Fatal("空字段不应命中")
	}
}
