package lyricsync_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"testing"

	"LunarSubsystem/LunarHarness/agents/AudioAligner"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/engine/selenode/transport"
)

// repoRoot 从测试文件位置解析仓库根：前一个用例可能已 os.Chdir，
// 不能再用相对 cwd 的 filepath.Abs。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := stdruntime.Caller(0)
	if !ok {
		t.Fatal("定位测试文件失败")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../../.."))
}

// TestAlignWithoutHook 对齐能力未注入时必须直接放弃，由调用方退回估算时间轴。
func TestAlignWithoutHook(t *testing.T) {
	previous := lyricsync.AlignFunc
	lyricsync.AlignFunc = nil
	t.Cleanup(func() { lyricsync.AlignFunc = previous })

	if _, _, ok := lyricsync.Align(context.Background(), "missing.wav", []string{"第一句"}); ok {
		t.Fatal("对齐能力不可用时不应返回校准结果")
	}
}

// TestAlignStarSong 用《星月之歌》整曲实机对齐：首行约 16 秒起唱，
// 末行约 51 秒起、演唱在 58 秒左右结束（早期 ASR 窗口扫描与人工核对一致）。
func TestAlignStarSong(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatal(err)
	}
	defer runtime.Shutdown()
	transport.Install()
	defer transport.Uninstall()

	previousAlign, previousSeparate := lyricsync.AlignFunc, lyricsync.SeparateFunc
	t.Cleanup(func() {
		lyricsync.AlignFunc = previousAlign
		lyricsync.SeparateFunc = previousSeparate
	})
	lyricsync.AlignFunc = AudioAligner.Align
	if runtime.SeparateEnabled() {
		lyricsync.SeparateFunc = AudioAligner.Separate
	} else {
		lyricsync.SeparateFunc = nil
	}
	if !runtime.AlignEnabled() {
		t.Skip("selenode_runtime_6.dll 未就绪")
	}

	lines := []string{
		"银色月光入梦境", "洗净了尘世的影", "清风在指尖轻绕", "诉说着永恒的约",
		"星月交织在深海", "温柔如水在心尖徘徊", "那是跨越时空的爱", "在寂静中静静流转",
	}
	path := filepath.Join(root, "local_data/multimedia/generated/星月之歌/星月之歌.wav")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("样例音频缺失: %v", err)
	}
	starts, end, ok := lyricsync.Align(context.Background(), path, lines)
	if !ok {
		t.Fatal("强制对齐没有返回可用时间轴")
	}
	t.Logf("starts=%v end=%.2f", starts, end)
	if starts[0] < 14 || starts[0] > 19 {
		t.Fatalf("首行起点应在前奏结束附近（约 16 秒），实际 %.2f", starts[0])
	}
	if starts[7] < 45 || starts[7] > 54 {
		t.Fatalf("末行起点应在 45-54 秒，实际 %.2f", starts[7])
	}
	if end < 52 || end > 62 {
		t.Fatalf("演唱结束应在 52-62 秒，实际 %.2f", end)
	}
	for i := 1; i < len(starts); i++ {
		if starts[i] <= starts[i-1] {
			t.Fatalf("第 %d 行起点未递增：%v", i+1, starts)
		}
	}
}

// TestSeparateStarSong 直接验收人声分离：返回 16kHz 单声道 PCM，
// 时长与整曲一致，且人声轨非静音（对齐链路里分离失败会被静默跳过，
// 这里必须单独断言，避免分离故障被对齐结果掩盖）。
func TestSeparateStarSong(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatal(err)
	}
	defer runtime.Shutdown()
	if !runtime.SeparateEnabled() {
		t.Skip("selenode_runtime_6.dll 未提供人声分离")
	}

	path := filepath.Join(root, "local_data/multimedia/generated/星月之歌/星月之歌.wav")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("样例音频缺失: %v", err)
	}
	req, err := json.Marshal(map[string]string{"audio_path": path})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := runtime.Separate("", string(req))
	if err != nil {
		t.Fatalf("人声分离失败: %v", err)
	}
	var out struct {
		SampleRate int    `json:"sample_rate"`
		NSamples   int64  `json:"n_samples"`
		SamplesB64 string `json:"samples_b64"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("分离结果不是合法 JSON: %v", err)
	}
	if out.SampleRate != 16000 {
		t.Fatalf("采样率 = %d, want 16000", out.SampleRate)
	}
	pcm, err := base64.StdEncoding.DecodeString(out.SamplesB64)
	if err != nil {
		t.Fatalf("PCM base64 解码失败: %v", err)
	}
	if len(pcm)%4 != 0 || len(pcm)/4 != int(out.NSamples) {
		t.Fatalf("PCM 长度异常: bytes=%d n_samples=%d", len(pcm), out.NSamples)
	}
	seconds := float64(out.NSamples) / 16000.0
	if seconds < 40 || seconds > 120 {
		t.Fatalf("分离音频时长异常: %.2fs", seconds)
	}
	var sum float64
	var peak float64
	for i := 0; i+4 <= len(pcm); i += 4 {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[i:])))
		if math.IsNaN(v) || math.IsInf(v, 0) {
			t.Fatalf("人声轨含非有限采样 @%d", i/4)
		}
		sum += v * v
		if math.Abs(v) > peak {
			peak = math.Abs(v)
		}
	}
	rms := math.Sqrt(sum / float64(out.NSamples))
	t.Logf("vocals=%.2fs rms=%.5f peak=%.4f", seconds, rms, peak)
	if rms < 1e-3 {
		t.Fatalf("人声轨近似静音: rms=%g", rms)
	}
}
