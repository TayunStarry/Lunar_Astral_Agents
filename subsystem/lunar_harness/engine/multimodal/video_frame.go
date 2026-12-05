package multimodal

// video_frame.go 时间刻度格式化（观看切片与日志共用）。

import (
	"fmt"
	"time"
)

// FormatSeconds 秒 → "HH:MM:SS" 时间刻度字符串
func FormatSeconds(t float64) string {
	d := time.Duration(t * float64(time.Second))
	return fmt.Sprintf("%02d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}
