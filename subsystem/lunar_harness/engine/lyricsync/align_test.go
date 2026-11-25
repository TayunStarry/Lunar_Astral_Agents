package lyricsync

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
)

// TestAlignStarSong 用《星月之歌》实机校准：首行实际约 16 秒起唱，
// 末行约 51 秒起、演唱在 56 秒左右结束（人工按 1 秒窗口转写核对）。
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

	lines := []string{
		"银色月光入梦境", "洗净了尘世的影", "清风在指尖轻绕", "诉说着永恒的约",
		"星月交织在深海", "温柔如水在心尖徘徊", "那是跨越时空的爱", "在寂静中静静流转",
	}
	path := filepath.Join(root, "local_data/audios/generated/星月之歌/星月之歌.wav")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("样例音频缺失: %v", err)
	}
	starts, end, ok := Align(path, lines)
	if !ok {
		t.Fatal("对齐失败：ASR 扫描没有找到可靠锚点")
	}
	t.Logf("starts=%v end=%.2f", starts, end)
	if starts[0] < 14 || starts[0] > 19 {
		t.Fatalf("首行起点应在前奏结束附近（约 16 秒），实际 %.2f", starts[0])
	}
	if starts[7] < 46 || starts[7] > 54 {
		t.Fatalf("末行起点应在 46-54 秒，实际 %.2f", starts[7])
	}
	if end < 53 || end > 59 {
		t.Fatalf("演唱结束应在 53-59 秒，实际 %.2f", end)
	}
	for i := 1; i < len(starts); i++ {
		if starts[i] <= starts[i-1] {
			t.Fatalf("第 %d 行起点未递增：%v", i+1, starts)
		}
	}
}
