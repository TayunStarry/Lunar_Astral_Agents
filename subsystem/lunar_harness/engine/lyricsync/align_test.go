package lyricsync_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/agents/AudioAligner"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/engine/selenode/transport"
)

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
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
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
	path := filepath.Join(root, "local_data/audios/generated/星月之歌/星月之歌.wav")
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
