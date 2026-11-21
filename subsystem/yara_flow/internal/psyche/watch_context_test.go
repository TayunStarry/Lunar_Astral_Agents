package psyche

import (
	"strings"
	"testing"
)

func TestDanmakuHotspotsFiltersSpamAndAlignsSubtitle(t *testing.T) {
	var items []DanmakuItem
	for i := 0; i < 40; i++ {
		items = append(items, DanmakuItem{TimeSec: 0, Text: "前方高能"})
	}
	items = append(items,
		DanmakuItem{TimeSec: 61, Text: "这个讲得好"},
		DanmakuItem{TimeSec: 62, Text: "学到了"},
		DanmakuItem{TimeSec: 64, Text: "第一次见"},
	)
	track := &SubtitleTrack{Lines: []SubtitleLine{
		{From: 60, To: 66, Text: "这里开始讲重点"},
	}}
	got := danmakuHotspots(items, track, 120, 3)
	if strings.Contains(got, "前方高能×") && strings.Contains(got, "40 条弹幕") {
		t.Fatalf("命中刷屏波时不该把它当热区:\n%s", got)
	}
	if !strings.Contains(got, "[01:00-01:15]") {
		t.Fatalf("热区应落在 61~64 秒所在的桶:\n%s", got)
	}
	if !strings.Contains(got, "此刻台词：这里开始讲重点") {
		t.Fatalf("热区应带上对应字幕:\n%s", got)
	}
	if !strings.Contains(got, "已剔除疑似刷屏") {
		t.Fatalf("应说明剔除了刷屏:\n%s", got)
	}
}

func TestSampleDanmakuAcrossTimelineCoversWholeVideo(t *testing.T) {
	var items []DanmakuItem
	for i := 0; i < 100; i++ {
		items = append(items, DanmakuItem{TimeSec: float64(i), Text: "弹幕"})
	}
	got := sampleDanmakuAcrossTimeline(items, 10)
	if len(got) != 10 {
		t.Fatalf("应抽样到 10 条，got %d", len(got))
	}
	if got[0].TimeSec != 0 || got[len(got)-1].TimeSec != 99 {
		t.Fatalf("应覆盖开头和结尾，got first=%v last=%v", got[0].TimeSec, got[len(got)-1].TimeSec)
	}
}

func TestDanmakuSampleSkipsTooShort(t *testing.T) {
	items := []DanmakuItem{{Text: "a"}, {Text: "正常弹幕"}, {Text: "另一条"}}
	if got := danmakuSample(items, 2); got != "正常弹幕 / 另一条" {
		t.Fatalf("应跳过单字弹幕，got %q", got)
	}
}
