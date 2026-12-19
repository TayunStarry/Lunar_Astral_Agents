//go:build windows

package runtime

// tts_design_regression_test.go Qwen3-TTS VoiceDesign：1.7B talker 的 GGUF
// 元数据使用 qwen3tts.talker.* 命名，回归其装载与出音。需要 HT_TTS_DESIGN=1。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTTSVoiceDesign(t *testing.T) {
	if os.Getenv("HT_TTS_DESIGN") != "1" {
		t.Skip("未设置 HT_TTS_DESIGN=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	req, _ := json.Marshal(map[string]any{
		"text":     "你好。",
		"lang":     "zh",
		"instruct": "female, young adult, moderate pitch",
		"threads":  8,
	})
	raw, err := SpeechSynthesize("voice_design", string(req))
	if err != nil {
		t.Fatalf("VoiceDesign 合成失败: %v", err)
	}
	var out struct {
		NSamples   int    `json:"n_samples"`
		SampleRate int    `json:"sample_rate"`
		Frames     int    `json:"tts_codec_frames"`
		StopReason string `json:"tts_stop_reason"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("语音结果不是合法 JSON: %v", err)
	}
	sec := float64(out.NSamples) / float64(out.SampleRate)
	if out.NSamples <= 0 || out.SampleRate != 24000 || sec > 20 {
		t.Fatalf("VoiceDesign 结果非法: n=%d rate=%d duration=%.2fs", out.NSamples, out.SampleRate, sec)
	}
	if out.Frames <= 0 || (out.StopReason != "eos" && out.StopReason != "length_cap" && out.StopReason != "max_tokens") {
		t.Fatalf("VoiceDesign 停止语义非法: frames=%d stop=%q", out.Frames, out.StopReason)
	}
	t.Logf("voice_design samples=%d rate=%d duration=%.2fs frames=%d stop=%s",
		out.NSamples, out.SampleRate, sec, out.Frames, out.StopReason)

	// 同一句用极小的 max_tokens 触发 max_tokens 停止分支，验证 C++ 帧计数/停止原因透传。
	shortReq, _ := json.Marshal(map[string]any{
		"text":       "你好。",
		"lang":       "zh",
		"instruct":   "female, young adult, moderate pitch",
		"max_tokens": 4,
		"threads":    8,
	})
	shortRaw, err := SpeechSynthesize("voice_design", string(shortReq))
	if err != nil {
		t.Fatalf("VoiceDesign max_tokens 分支合成失败: %v", err)
	}
	var shortOut struct {
		NSamples   int    `json:"n_samples"`
		Frames     int    `json:"tts_codec_frames"`
		StopReason string `json:"tts_stop_reason"`
	}
	if err := json.Unmarshal([]byte(shortRaw), &shortOut); err != nil {
		t.Fatalf("VoiceDesign max_tokens 结果不是合法 JSON: %v", err)
	}
	if shortOut.Frames != 4 || shortOut.StopReason != "max_tokens" || shortOut.NSamples <= 0 {
		t.Fatalf("VoiceDesign max_tokens 停止语义非法: frames=%d stop=%q n=%d",
			shortOut.Frames, shortOut.StopReason, shortOut.NSamples)
	}
	t.Logf("voice_design stop_reason propagation: frames=%d stop=%s samples=%d",
		shortOut.Frames, shortOut.StopReason, shortOut.NSamples)
}
