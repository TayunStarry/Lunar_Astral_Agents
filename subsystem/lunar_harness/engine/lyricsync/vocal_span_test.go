package lyricsync

import "testing"

// TestVocalSpan 语音活动检测应忽略前后静音，只框住有能量的区间。
func TestVocalSpan(t *testing.T) {
	const rate = 16000
	samples := make([]float32, rate*10)
	for i := rate * 3; i < rate*7; i++ {
		samples[i] = 0.2
	}
	start, end, ok := vocalSpan(samples, rate)
	if !ok {
		t.Fatal("应检测到人声区间")
	}
	if start < 2.5 || start > 3.5 {
		t.Fatalf("起点应约 3 秒，实际 %.2f", start)
	}
	if end < 6.5 || end > 7.5 {
		t.Fatalf("终点应约 7 秒，实际 %.2f", end)
	}
}
