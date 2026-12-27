//go:build windows

package runtime

// music_regression_test.go MiniMax Music3 全链路：装载、LM 生成音频码、
// DiT 出曲、落盘 WAV。需要设置 HT_MUSIC=1。

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// musicWAVSeconds 从 WAV 头计算时长（只用于回归日志）。
func musicWAVSeconds(data []byte) float64 {
	if len(data) < 44 {
		return 0
	}
	byteRate := binary.LittleEndian.Uint32(data[28:32])
	if byteRate == 0 {
		return 0
	}
	return float64(len(data)-44) / float64(byteRate)
}

// TestMusicChain 生成一段短曲并校验 WAV 落盘与设备切换。
func TestMusicChain(t *testing.T) {
	if os.Getenv("HT_MUSIC") != "1" {
		t.Skip("未设置 HT_MUSIC=1")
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

	outDir := filepath.Join(root, "environment/test/tests/selenode/bench/music_reg")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建输出目录失败: %v", err)
	}
	req, _ := json.Marshal(map[string]any{
		"caption":  "calm piano and soft strings, gentle night ambience",
		"lyrics":   "[verse]\n月光落在安静的窗台\n[chorus]\n让夜色慢下来",
		"duration": 8,
		"steps":    8,
		"seed":     20261203,
		"out_dir":  outDir,
		"out_base": "reg_music",
	})
	var tracks int
	start := time.Now()
	raw, err := GenerateMusic("", string(req), func(stage string, index, total int) {
		if stage == "track" {
			tracks = total
		}
	})
	if err != nil {
		t.Fatalf("音乐生成失败: %v", err)
	}
	elapsed := time.Since(start)

	var out struct {
		SampleRate int `json:"sample_rate"`
		Channels   int `json:"channels"`
		Tracks     []struct {
			Path       string `json:"path"`
			NSamples   int    `json:"n_samples"`
			SampleRate int    `json:"sample_rate"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("音乐结果不是合法 JSON: %v", err)
	}
	if len(out.Tracks) == 0 || out.Tracks[0].Path == "" || out.Tracks[0].NSamples <= 0 {
		t.Fatalf("音乐结果非法: %s", raw)
	}
	data, err := os.ReadFile(out.Tracks[0].Path)
	if err != nil {
		t.Fatalf("读取生成的 WAV 失败: %v", err)
	}
	sec := musicWAVSeconds(data)
	if sec < 4 {
		t.Fatalf("生成音频过短：%.2fs", sec)
	}
	if out.SampleRate != 44100 || out.Channels != 2 {
		t.Fatalf("音频格式不符：rate=%d channels=%d", out.SampleRate, out.Channels)
	}
	t.Logf("music tracks=%d (progress=%d) elapsed=%s bytes=%d duration=%.2fs rate=%d ch=%d",
		len(out.Tracks), tracks, elapsed, len(data), sec, out.SampleRate, out.Channels)

	// 音乐占用 gpu_generate 槽位，出曲后必须能切回文本模型。
	reply, err := Chat("default_reasoning",
		`{"messages":[{"role":"user","content":"只回复两个字：正常"}],"max_tokens":8,"temperature":0.2,"thinking":false}`, nil)
	if err != nil {
		t.Fatalf("出曲后切回 LLM 失败: %v", err)
	}
	t.Logf("switch_back=%s", reply)
}
