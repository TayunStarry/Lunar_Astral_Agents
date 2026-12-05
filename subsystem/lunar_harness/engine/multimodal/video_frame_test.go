package multimodal

// video_frame_test.go 时间刻度格式化。

import "testing"

// TestFormatSeconds 整秒刻度；亚秒部分向下取整。
func TestFormatSeconds(t *testing.T) {
	cases := map[float64]string{
		0:       "00:00:00",
		0.042:   "00:00:00",
		59.9:    "00:00:59",
		60:      "00:01:00",
		3661:    "01:01:01",
		86399.9: "23:59:59",
	}
	for seconds, want := range cases {
		if got := FormatSeconds(seconds); got != want {
			t.Fatalf("FormatSeconds(%.3f) = %s，期望 %s", seconds, got, want)
		}
	}
}
