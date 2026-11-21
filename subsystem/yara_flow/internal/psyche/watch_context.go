package psyche

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// watchMaterial 一次观看真正拿到的素材。六路互补：
//   - 元信息/简介：它自称是什么
//   - 官方字幕：它到底说了什么（最准、最省）
//   - 弹幕热区：观众在哪一段炸了
//   - 热评：看完的人怎么想
//   - 封面描述/抽帧：长什么样
//
// 任何一路缺失都不影响其它路；模型自己根据"有哪些素材"决定该怎么看。
type watchMaterial struct {
	Danmaku   []DanmakuItem
	Comments  []Comment
	Subtitles *SubtitleTrack
	CoverDesc string
	ScanSec   int
	Frames    []string
	// FrameTimes 每帧大约对应视频第几秒，用来让模型把台词和画面对上。
	FrameTimes []float64
}

// frameTimes 按均匀抽帧的位置估算每帧时间点；抽帧命令是 fps=frames/scan，首帧落在第一个间隔末尾。
func frameTimes(scanSec, frames int) []float64 {
	if scanSec <= 0 || frames <= 0 {
		return nil
	}
	out := make([]float64, frames)
	for i := range out {
		out[i] = float64(i+1) * float64(scanSec) / float64(frames)
	}
	return out
}

// hasVision 这次是否真的看到了画面。
func (m watchMaterial) hasVision() bool { return len(m.Frames) > 0 }

func (m watchMaterial) subtitleLines() int {
	if m.Subtitles == nil {
		return 0
	}
	return len(m.Subtitles.Lines)
}

// danmakuHotspots 把弹幕按时间分桶，剔掉刷屏波，再按有效条数取最热的几段，
// 每段带上对应时间的字幕。这样模型看到的是"观众在哪一段炸了"，而不是开场刷屏。
func danmakuHotspots(items []DanmakuItem, track *SubtitleTrack, durationSec, top int) string {
	if len(items) == 0 {
		return ""
	}
	if top <= 0 {
		top = 5
	}
	if durationSec <= 0 {
		durationSec = 60
	}
	bucket := 30
	switch {
	case durationSec < 180:
		bucket = 15
	case durationSec > 1800:
		bucket = 60
	}

	// 归一化统计：同一句（去掉标点/空白后）占全片 >30% 且 ≥20 条，按刷屏剔除。
	norm := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				return r
			}
			return -1
		}, s)
	}
	all := make(map[string]int)
	for _, it := range items {
		k := norm(it.Text)
		if k == "" {
			k = "<纯符号>"
		}
		all[k]++
	}
	spam := make(map[string]bool)
	for k, n := range all {
		if n >= 20 && float64(n)/float64(len(items)) > 0.3 {
			spam[k] = true
		}
	}

	type bucketStat struct {
		start int
		raw   int
		texts map[string]int
	}
	buckets := make(map[int]*bucketStat)
	for _, it := range items {
		if it.TimeSec < 0 {
			continue
		}
		k := int(it.TimeSec) / bucket
		b := buckets[k]
		if b == nil {
			b = &bucketStat{start: k * bucket, texts: make(map[string]int)}
			buckets[k] = b
		}
		b.raw++
		nk := norm(it.Text)
		if nk == "" || spam[nk] {
			continue
		}
		b.texts[strings.TrimSpace(it.Text)]++
	}
	stats := make([]*bucketStat, 0, len(buckets))
	for _, b := range buckets {
		stats = append(stats, b)
	}
	sort.Slice(stats, func(i, j int) bool {
		if len(stats[i].texts) != len(stats[j].texts) {
			return len(stats[i].texts) > len(stats[j].texts)
		}
		return stats[i].start < stats[j].start
	})

	var out []string
	for _, b := range stats {
		if len(out) >= top || len(b.texts) == 0 {
			continue
		}
		hot := make([]string, 0, 5)
		for t, n := range b.texts {
			if n > 1 {
				hot = append(hot, fmt.Sprintf("%s×%d", cleanText(t, 40), n))
			} else {
				hot = append(hot, cleanText(t, 40))
			}
			if len(hot) >= 5 {
				break
			}
		}
		line := fmt.Sprintf("[%s-%s] %d 条弹幕：%s",
			mmss(float64(b.start)), mmss(float64(b.start+bucket)), len(b.texts), strings.Join(hot, " | "))
		if sub := subtitleAt(track, float64(b.start+bucket/2)); sub != "" {
			line += "（此刻台词：" + cleanText(sub, 60) + "）"
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(strings.Join(out, "\n"))
	if len(spam) > 0 {
		fmt.Fprintf(&sb, "\n（已剔除疑似刷屏：%d 种重复句）", len(spam))
	}
	return sb.String()
}

// danmakuSample 取一小段原始弹幕作为补充；优先取非刷屏、长度≥2 的。
func danmakuSample(items []DanmakuItem, limit int) string {
	if limit <= 0 {
		limit = 20
	}
	var out []string
	for _, it := range items {
		t := strings.TrimSpace(it.Text)
		if len([]rune(t)) < 2 {
			continue
		}
		out = append(out, t)
		if len(out) >= limit {
			break
		}
	}
	return strings.Join(out, " / ")
}
