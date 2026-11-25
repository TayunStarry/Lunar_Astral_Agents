package Musician

// storyboard_test.go 分镜连续性与绘制通道出口。

import (
	"context"
	"strings"
	"testing"
)

// TestPaintShotsCarriesPreviousFrame 第二幅的提示词必须包含上一幅画面内容，
// 否则同一支 MV 会出现角色、服装与光线跳变。
func TestPaintShotsCarriesPreviousFrame(t *testing.T) {
	old := ImageHook
	t.Cleanup(func() { ImageHook = old })

	var prompts []string
	ImageHook = func(_ context.Context, req ShotImageRequest) (ShotImageResult, error) {
		prompts = append(prompts, req.Prompt)
		return ShotImageResult{Handle: "@I.001"}, nil
	}
	plan := mvPlan{
		Title: "连续性",
		Shots: []shotPlan{
			{Line: 1, Prompt: "red-haired girl standing under a snowfall"},
			{Line: 2, Prompt: "the same girl reaching for a falling star"},
		},
	}
	if _, err := paintShots(context.Background(), plan, "continuity"); err != nil {
		t.Fatalf("绘制失败：%v", err)
	}
	if len(prompts) != 2 {
		t.Fatalf("应绘制 2 幅，实际 %d", len(prompts))
	}
	if !strings.Contains(prompts[1], "red-haired girl standing under a snowfall") {
		t.Fatalf("第二幅提示词没有继承上一幅内容：%q", prompts[1])
	}
	if !strings.Contains(prompts[1], "the same girl reaching for a falling star") {
		t.Fatalf("第二幅提示词丢失了本幅内容：%q", prompts[1])
	}
	if strings.Contains(prompts[0], "上一幅画面") {
		t.Fatalf("第一幅不应拼接不存在的上一幅：%q", prompts[0])
	}
}
