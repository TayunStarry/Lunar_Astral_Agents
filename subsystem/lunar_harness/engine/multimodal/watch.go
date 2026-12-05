package multimodal

// watch.go 观看切片的时间划分。
//
// 抽帧完全由原生媒体层完成（c++/media）：Go 侧只决定「看哪几段时间」，
// 每段以原始 URL + 起止时间交给引擎，帧数、帧率、尺寸由引擎自动定档。
// 视频按 MediaChunkSeconds 秒切片（最多 WatchMaxSlices 片），动图整体视为一片。

import (
	"math"
)

// SplitMediaSegments 计算观看切片：每 MediaChunkSeconds 秒一片，
// 丢弃不足 1 秒的尾巴（下载截断常见）；maxSlices > 0 时从开头截取该片数，
// maxSlices <= 0 时返回全部切片（观看成本上限由调用方处理）。
func SplitMediaSegments(duration float64, maxSlices int) []MediaSegment {
	if duration <= 0 {
		return nil
	}
	count := max(int(math.Ceil(duration/MediaChunkSeconds)), 1)
	if maxSlices <= 0 {
		maxSlices = count
	}
	segments := make([]MediaSegment, 0, count)
	for i := 0; i < count && i < maxSlices; i++ {
		start := float64(i) * MediaChunkSeconds
		end := math.Min(start+MediaChunkSeconds, duration)
		if end-start < 1.0 {
			continue
		}
		segments = append(segments, MediaSegment{Start: start, End: end})
	}
	if len(segments) == 0 {
		segments = append(segments, MediaSegment{Start: 0, End: duration})
	}
	return segments
}
