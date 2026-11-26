package Musician

// storyboard_test.go 分镜连续性与绘制通道出口。

import (
	"context"
	"strings"
	"testing"
)

// TestPaintShotsCarriesPreviousFrame 第二帧必须把上一帧画面作为独立上下文传出，
// 否则同一支 MV 会出现角色、服装与光线跳变。
func TestPaintShotsCarriesPreviousFrame(t *testing.T) {
	old := ImageHook
	t.Cleanup(func() { ImageHook = old })

	type request struct {
		prompt   string
		previous string
	}
	var requests []request
	ImageHook = func(_ context.Context, req ShotImageRequest) (ShotImageResult, error) {
		requests = append(requests, request{prompt: req.Prompt, previous: req.Previous})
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
	if len(requests) != 2 {
		t.Fatalf("应绘制 2 幅，实际 %d", len(requests))
	}
	if requests[0].previous != "" {
		t.Fatalf("第一帧不应带上一帧：%q", requests[0].previous)
	}
	if !strings.Contains(requests[1].previous, "red-haired girl standing under a snowfall") {
		t.Fatalf("第二帧没有继承上一帧内容：%q", requests[1].previous)
	}
	if requests[1].prompt != "the same girl reaching for a falling star" {
		t.Fatalf("本帧提示词被改写：%q", requests[1].prompt)
	}
}

// TestPaintShotsCarriesWholeCast 每一帧都要带全片人物设定，
// 避免第一帧没出现名字就被画成陌生人、第二帧才突然变回固定角色。
func TestPaintShotsCarriesWholeCast(t *testing.T) {
	old := ImageHook
	t.Cleanup(func() { ImageHook = old })

	var casts [][]CastMember
	ImageHook = func(_ context.Context, req ShotImageRequest) (ShotImageResult, error) {
		casts = append(casts, req.Cast)
		return ShotImageResult{Handle: "@I.001"}, nil
	}
	plan := mvPlan{
		Title: "人设",
		Cast: []CastMember{
			{Name: "望舒", Role: "写信的女孩", Look: "黑色长卷发，浅金色瞳，月白色长裙，银月胸针"},
			{Name: "琉璃", Role: "妹妹", Look: ""},
		},
		Shots: []shotPlan{
			{Line: 1, Prompt: "望舒 standing by a moonlit window"},
			{Line: 2, Prompt: "望舒 walking under the stars"},
		},
	}
	if _, err := paintShots(context.Background(), plan, "cast"); err != nil {
		t.Fatalf("绘制失败：%v", err)
	}
	if len(casts) != 2 {
		t.Fatalf("应绘制 2 幅，实际 %d", len(casts))
	}
	for i, cast := range casts {
		if len(cast) != 2 {
			t.Fatalf("第 %d 帧人设数量不对：%+v", i+1, cast)
		}
		if cast[0].Name != "望舒" || cast[0].Look != "黑色长卷发，浅金色瞳，月白色长裙，银月胸针" {
			t.Fatalf("第 %d 帧人设被改写：%+v", i+1, cast[0])
		}
	}
}
