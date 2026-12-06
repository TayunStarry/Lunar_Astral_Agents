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
		"text":     "你好，这是统一语音引擎的声音设计测试。",
		"lang":     "zh",
		"instruct": "female, young adult, moderate pitch",
	})
	raw, err := SpeechSynthesize("qwen-tts-3-voicedesign-1.7b", string(req))
	if err != nil {
		t.Fatalf("VoiceDesign 合成失败: %v", err)
	}
	var out struct {
		NSamples   int `json:"n_samples"`
		SampleRate int `json:"sample_rate"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("语音结果不是合法 JSON: %v", err)
	}
	sec := float64(out.NSamples) / float64(out.SampleRate)
	if out.NSamples <= 0 || out.SampleRate != 24000 || sec > 20 {
		t.Fatalf("VoiceDesign 结果非法: n=%d rate=%d duration=%.2fs", out.NSamples, out.SampleRate, sec)
	}
	t.Logf("voice_design samples=%d rate=%d duration=%.2fs", out.NSamples, out.SampleRate, sec)
}
