package Musician

// mv_test.go MV 页面结构：分镜按歌词行号与时间轴双重锚定，页面脚本只读
// data-start / data-end，不存在随机轮播、随机转场或手动对时面板。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/musicgen"
)

// TestRenderMVPageAnchorsShotsToLines 页面必须输出每行歌词的起止时间与每幅分镜的显示区间。
func TestRenderMVPageAnchorsShotsToLines(t *testing.T) {
	page := mvPage{
		Title:        "月海信标",
		Meta:         "风格 电子流行 · 1:08 · 2 幅分镜",
		Audio:        "./moonlight.wav",
		DurationText: "1:08",
		Seconds:      "68.00",
		Lines: []mvLineView{
			{Text: "潮汐把夜色推上岸", Section: "主歌", ShowSection: true, Start: "0.00", End: "12.00"},
			{Text: "我在月海点亮一盏灯", Start: "12.00", End: "24.00"},
		},
		Shots: []mvShotView{
			{Line: 1, Image: "./shot-1.png", Alt: "第一句", Start: "0.00", End: "12.00"},
			{Line: 2, Image: "./shot-2.png", Alt: "第二句", Start: "12.00", End: "68.00"},
		},
		ShotCount: 2,
		LineCount: 2,
	}

	html, err := renderMVPage(page)
	if err != nil {
		t.Fatalf("渲染 MV 页面失败：%v", err)
	}

	for _, want := range []string{
		`data-line="1"`,
		`data-line="2"`,
		`data-start="0.00"`,
		`data-start="12.00"`,
		`data-end="68.00"`,
		`./moonlight.wav`,
		`./shot-1.png`,
		`./shot-2.png`,
		`data-seconds="68.00"`,
		// 转场与歌词可读性：分镜按序号使用不同运动，歌词有独立衬底。
		`mv-shot.v0`,
		`#mv-lyrics`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
	if strings.Index(html, `data-line="1"`) > strings.Index(html, `data-line="2"`) {
		t.Fatal("分镜必须按行号顺序输出")
	}
	if strings.Contains(html, "Math.random") || strings.Contains(html, "setInterval") {
		t.Fatal("MV 页面不应包含随机或定时轮播逻辑")
	}
	for _, bad := range []string{"http://", "https://", "cdn."} {
		if strings.Contains(html, bad) {
			t.Fatalf("MV 页面不得依赖外部资源：%s", bad)
		}
	}

	// 页面不提供手动逐句对时面板与本地时间覆盖入口。
	for _, banned := range []string{"mv-timing", "t-start", "t-end", "localStorage", "逐句对时"} {
		if strings.Contains(html, banned) {
			t.Fatalf("页面不应出现手动对时机制 %q", banned)
		}
	}
}

// TestBindShotTimeline 分镜区间首尾相接：不重叠、不越界，空档由上一幅延续。
func TestBindShotTimeline(t *testing.T) {
	lines := []lyricLine{
		{Index: 1, Start: 0, End: 10},
		{Index: 2, Start: 10, End: 20},
		{Index: 3, Start: 20, End: 30},
		{Index: 4, Start: 30, End: 40},
	}
	// 第 2 句的分镜绘制失败：第 1 幅必须延续到第 3 句正式开始的 20 秒。
	shots := []paintedShot{
		{Line: 1, Handle: "a", Alt: "一"},
		{Line: 3, Handle: "b", Alt: "三"},
		{Line: 4, Handle: "c", Alt: "四"},
	}
	bound := bindShotTimeline(shots, lines, 40)
	if len(bound) != 3 {
		t.Fatalf("应保留 3 幅分镜，实际 %d", len(bound))
	}
	if bound[0].start != 0 || bound[0].end != 20 {
		t.Fatalf("首幅应覆盖 0~20 秒（含空档延续），实际 %.2f~%.2f", bound[0].start, bound[0].end)
	}
	if bound[1].start != 20 || bound[1].end != 30 {
		t.Fatalf("第二幅应为 20~30 秒，实际 %.2f~%.2f", bound[1].start, bound[1].end)
	}
	if bound[2].start != 30 || bound[2].end != 40 {
		t.Fatalf("末幅应延续到整曲结尾，实际 %.2f~%.2f", bound[2].start, bound[2].end)
	}
	for i := 1; i < len(bound); i++ {
		if bound[i].start < bound[i-1].end {
			t.Fatalf("分镜区间重叠：第 %d 幅起点 %.2f 早于上一幅终点 %.2f", i+1, bound[i].start, bound[i-1].end)
		}
	}
}

// TestBindShotTimelineDropsInvalid 行号越界、重复与倒序的分镜必须丢弃。
func TestBindShotTimelineDropsInvalid(t *testing.T) {
	lines := []lyricLine{{Index: 1, Start: 0, End: 5}, {Index: 2, Start: 5, End: 10}}
	shots := []paintedShot{
		{Line: 2, Handle: "b"},
		{Line: 1, Handle: "a"},
		{Line: 3, Handle: "x"},
		{Line: 2, Handle: "dup"},
	}
	bound := bindShotTimeline(shots, lines, 10)
	if len(bound) != 1 || bound[0].handle != "b" {
		t.Fatalf("只应保留合法且递增的首幅分镜，实际 %+v", bound)
	}
	if bound[0].start != 5 || bound[0].end != 10 {
		t.Fatalf("合法分镜区间应为 5~10 秒，实际 %.2f~%.2f", bound[0].start, bound[0].end)
	}
}

// TestWriteMVTimelineSchema 时间轴文件与 Art Studio 使用同一结构，且落在作品文件夹内。
func TestWriteMVTimelineSchema(t *testing.T) {
	dir := t.TempDir()
	plan := mvPlan{
		Title: "月海信标",
		Lines: []lyricLine{
			{Text: "潮汐把夜色推上岸", Start: 0, End: 12.34},
			{Text: "我在月海点亮一盏灯", Start: 12.34, End: 24.56},
		},
	}
	audio := musicgen.Result{RelPath: "multimedia/generated/moonlight/moonlight.wav", Duration: 68}
	if err := writeMVTimeline(dir, plan, audio, 68); err != nil {
		t.Fatalf("写入时间轴失败：%v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, mvTimelineFile))
	if err != nil {
		t.Fatalf("读取时间轴失败：%v", err)
	}
	var doc mvTimelineDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("时间轴不是合法 JSON：%v", err)
	}
	if doc.Version != 1 || doc.Title != "月海信标" || doc.Audio != "moonlight.wav" {
		t.Fatalf("时间轴头部字段不正确：%+v", doc)
	}
	if doc.Duration != 68 || doc.TotalMs != 68000 || len(doc.Lines) != 2 {
		t.Fatalf("时间轴时长或行数不正确：%+v", doc)
	}
	if doc.Lines[0].Start != 0 || doc.Lines[0].End != 12.34 || doc.Lines[1].Text != "我在月海点亮一盏灯" {
		t.Fatalf("时间轴行数据不正确：%+v", doc.Lines)
	}
}
