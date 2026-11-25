package Musician

// mv_test.go MV 页面结构：分镜按歌词行号锚定，页面脚本只读 data-line / data-start，
// 不存在随机轮播或随机转场。

import (
	"strings"
	"testing"
)

// TestRenderMVPageAnchorsShotsToLines 页面必须输出每行歌词的起止时间与每幅分镜的起始行。
func TestRenderMVPageAnchorsShotsToLines(t *testing.T) {
	page := mvPage{
		Title:        "月海信标",
		Meta:         "风格 电子流行 · 1:08 · 2 幅分镜",
		Audio:        "../../audios/generated/moonlight/moonlight.wav",
		DurationText: "1:08",
		Seconds:      "68.00",
		Lines: []mvLineView{
			{Text: "潮汐把夜色推上岸", Section: "主歌", ShowSection: true, Start: "0.00", End: "12.00"},
			{Text: "我在月海点亮一盏灯", Start: "12.00", End: "24.00"},
		},
		Shots: []mvShotView{
			{Line: 1, Image: "../../multimedia/generated/moonlight/shot-1.png", Alt: "第一句"},
			{Line: 2, Image: "../../multimedia/generated/moonlight/shot-2.png", Alt: "第二句"},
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
		`../../audios/generated/moonlight/moonlight.wav`,
		`../../multimedia/generated/moonlight/shot-1.png`,
		`data-seconds="68.00"`,
		// 逐句对时面板：必须内嵌在页面里，且每句都有独立的起止输入框。
		`id="mv-timing"`,
		`class="t-start"`,
		`class="t-end"`,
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
}
