//go:build windows

package runtime

// media_regression_test.go 媒体层回归：webp 图片、mp4 视频、mp3 音频都从
// 「原始 URL + 句柄」进入统一媒体层，由媒体层按内容自动定档。
// mp3 走 ht_media_audio_wav 转 16k 单声道后交给 ASR。需要 HT_MEDIA=1。

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// mediaFileURL 把本地绝对路径转成媒体层可读的 file:// URL。
func mediaFileURL(path string) string {
	return "file:///" + strings.ReplaceAll(filepath.ToSlash(path), " ", "%20")
}

// mediaChatText 发一次带媒体片段的对话，返回正文。
func mediaChatText(t *testing.T, model, payload string) string {
	t.Helper()
	raw, err := Chat(model, payload, nil)
	if err != nil {
		t.Fatalf("媒体对话失败: %v", err)
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("媒体对话结果不是合法 JSON: %v (%s)", err, raw)
	}
	return strings.TrimSpace(out.Text)
}

// TestMediaPipeline webp / mp4 / mp3 原始 URL + 句柄。
func TestMediaPipeline(t *testing.T) {
	if os.Getenv("HT_MEDIA") != "1" {
		t.Skip("未设置 HT_MEDIA=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skipf("ffmpeg 不可用: %v", err)
	}
	work := filepath.Join(root, "environment/test/tests/selenode/bench/media_reg")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("创建媒体目录失败: %v", err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	// webp：仓库内真实样例。
	webpPath := filepath.Join(root, "local_data/multimedia/generated/20260507_195805.webp")
	if _, err := os.Stat(webpPath); err != nil {
		t.Skipf("webp 样例缺失: %v", err)
	}
	webpURL := mediaFileURL(webpPath)
	askImage := func(key string) string {
		req, _ := json.Marshal(map[string]any{
			"cache_key": key,
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "用一句话描述这张图。"},
					{"type": "image_url", "image_url": map[string]string{
						"url": webpURL, "handle": "@I.reg",
					}},
				},
			}},
			"max_tokens":  48,
			"temperature": 0,
			"thinking":    false,
		})
		return mediaChatText(t, "primary_reasoning", string(req))
	}
	img1, img2 := askImage("media_webp_1"), askImage("media_webp_2")
	if img1 == "" || img2 == "" {
		t.Fatalf("webp 描述为空: %q / %q", img1, img2)
	}
	for _, text := range []string{img1, img2} {
		if strings.Contains(text, "无法读取") || strings.Contains(text, "重新上传") {
			t.Fatalf("webp 未被媒体层读到：%q", text)
		}
	}
	t.Logf("webp url=%s text1=%q text2=%q", webpURL, img1, img2)

	// mp4：2 秒测试源，走视频片段 + 时间窗。
	mp4Path := filepath.Join(work, "reg_source.mp4")
	if _, err := os.Stat(mp4Path); err != nil {
		cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-f", "lavfi",
			"-i", "testsrc2=size=320x240:rate=10", "-t", "2", "-pix_fmt", "yuv420p", mp4Path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("生成 mp4 失败: %v (%s)", err, out)
		}
	}
	mp4URL := mediaFileURL(mp4Path)
	askVideo := func(key string) string {
		req, _ := json.Marshal(map[string]any{
			"cache_key": key,
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "用一句话描述这段视频。"},
					{"type": "video", "video": map[string]any{
						"url": mp4URL, "handle": "@V.reg", "start": 0, "end": 1,
					}},
				},
			}},
			"max_tokens":  48,
			"temperature": 0,
			"thinking":    false,
		})
		return mediaChatText(t, "primary_reasoning", string(req))
	}
	vid1, vid2 := askVideo("media_mp4_1"), askVideo("media_mp4_2")
	if vid1 == "" || vid2 == "" {
		t.Fatalf("mp4 描述为空: %q / %q", vid1, vid2)
	}
	for _, text := range []string{vid1, vid2} {
		if strings.Contains(text, "无法读取") || strings.Contains(text, "无法观看") {
			t.Fatalf("mp4 未被媒体层读到：%q", text)
		}
	}
	t.Logf("mp4 url=%s text1=%q text2=%q", mp4URL, vid1, vid2)

	// mp3：用真实人声参考音频转码，媒体层再转 16k 单声道 WAV 交给 ASR。
	mp3Path := filepath.Join(work, "reg_speech.mp3")
	speechWav := filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav")
	if _, err := os.Stat(speechWav); err != nil {
		t.Skipf("人声参考音频缺失: %v", err)
	}
	if _, err := os.Stat(mp3Path); err != nil {
		cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-i", speechWav,
			"-ac", "1", "-ar", "16000", "-codec:a", "libmp3lame", mp3Path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("生成 mp3 失败: %v (%s)", err, out)
		}
	}
	wavB64, err := MediaAudioWav(mediaFileURL(mp3Path))
	if err != nil {
		t.Fatalf("mp3 转 WAV 失败: %v", err)
	}
	wav, err := base64.StdEncoding.DecodeString(wavB64)
	if err != nil || len(wav) < 44 {
		t.Fatalf("mp3 转 WAV 结果非法: err=%v bytes=%d", err, len(wav))
	}
	if string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("转码结果不是 WAV: %q", wav[:12])
	}
	rate := binary.LittleEndian.Uint32(wav[24:28])
	channels := binary.LittleEndian.Uint16(wav[22:24])
	if rate != 16000 || channels != 1 {
		t.Fatalf("媒体层未定档到 16k 单声道：rate=%d channels=%d", rate, channels)
	}
	transcript, err := Transcribe("", wavB64, "wav")
	if err != nil {
		t.Fatalf("mp3 转写失败: %v", err)
	}
	if strings.TrimSpace(transcript) == "" {
		t.Fatal("mp3 转写结果为空")
	}
	t.Logf("mp3 url=%s wav_bytes=%d rate=%d ch=%d transcript=%q",
		mediaFileURL(mp3Path), len(wav), rate, channels, transcript)
}
