package Musician

// plan_test.go 创作蓝图的解析与时间轴：分镜必须落在真实歌词行上，时间轴必须单调有序。

import (
	"testing"
)

// TestParseLyricsSectionsAndLines 结构标签不占正文行，行首标签同行的正文仍算一行。
func TestParseLyricsSectionsAndLines(t *testing.T) {
	lyrics := "[intro]\n[verse]\n月光落在旧窗台\n[chorus] 让星海替我们告白\n越过漫长的等待\n[outro]"
	lines, tail := parseLyrics(lyrics)

	if len(lines) != 3 {
		t.Fatalf("正文行数应为 3，实际 %d：%+v", len(lines), lines)
	}
	if lines[0].Text != "月光落在旧窗台" || lines[0].Section != "verse" {
		t.Fatalf("第一行解析错误：%+v", lines[0])
	}
	if lines[1].Text != "让星海替我们告白" || lines[1].Section != "chorus" || !lines[1].ShowSection {
		t.Fatalf("行首标签解析错误：%+v", lines[1])
	}
	if lines[2].Index != 3 {
		t.Fatalf("正文行号应从 1 连续递增，实际 %d", lines[2].Index)
	}
	if tail != 0 {
		t.Fatalf("已移除固定器乐段判定，末尾不应再留下权重，实际 %v", tail)
	}
}

// TestBuildTimelineMonotonic 时间是按行序分配的，开始结束必须递增且落在整曲时长内。
func TestBuildTimelineMonotonic(t *testing.T) {
	lines, tail := parseLyrics("[verse]\n月光落下\n风吹开旧信\n[chorus]\n星海替我回答\n")
	var _ float64 = tail
	buildTimeline(lines, 60)

	previous := 0.0
	for _, line := range lines {
		if line.Start < previous-1e-9 {
			t.Fatalf("第 %d 行开始时间倒退了：%.2f < %.2f", line.Index, line.Start, previous)
		}
		if line.End < line.Start {
			t.Fatalf("第 %d 行结束早于开始：%.2f < %.2f", line.Index, line.End, line.Start)
		}
		if line.End > 60+1e-6 {
			t.Fatalf("第 %d 行超出整曲时长：%.2f", line.Index, line.End)
		}
		previous = line.End
	}
}

// TestNormalizeShotsClampAndSort 分镜行号必须夹紧到真实歌词行、去重并升序。
func TestNormalizeShotsClampAndSort(t *testing.T) {
	plan := normalizePlan(mvPlan{
		Title:  "月海信标",
		Lyrics: "[verse]\n第一句\n第二句\n第三句\n",
		Shots: []shotPlan{
			{Line: 9, Prompt: "shot too far"},
			{Line: 2, Prompt: "shot two"},
			{Line: 2, Prompt: "duplicate"},
			{Line: 0, Prompt: "shot zero"},
		},
	}, "写一首月海信标")

	if len(plan.Lines) != 3 {
		t.Fatalf("歌词行数应为 3，实际 %d", len(plan.Lines))
	}
	if len(plan.Shots) != 3 {
		t.Fatalf("去重后应剩 3 幅分镜，实际 %d：%+v", len(plan.Shots), plan.Shots)
	}
	previous := 0
	for i, shot := range plan.Shots {
		if shot.Line < 1 || shot.Line > len(plan.Lines) {
			t.Fatalf("第 %d 幅分镜行号越界：%d", i+1, shot.Line)
		}
		if shot.Line <= previous {
			t.Fatalf("分镜行号没有严格递增：%d <= %d", shot.Line, previous)
		}
		if shot.Prompt == "" {
			t.Fatalf("第 %d 幅分镜缺少画面描述", i+1)
		}
		previous = shot.Line
	}
}

// TestNormalizePlanClampsTuning 调参必须落在 Music 3 允许区间内。
func TestNormalizePlanClampsTuning(t *testing.T) {
	plan := normalizePlan(mvPlan{
		Title:    "测试",
		Caption:  "test caption",
		Lyrics:   "[verse]\n一句歌词\n",
		Duration: 9999,
		Steps:    999,
		LMCfg:    9.9,
		LMTopK:   999,
		DitCfg:   0.1,
		PeakClip: 999,
		Seed:     -5,
	}, "测试")

	if plan.Duration != 360 {
		t.Fatalf("时长应夹紧到 360，实际 %v", plan.Duration)
	}
	if plan.Steps != 50 {
		t.Fatalf("步数应夹紧到 50，实际 %d", plan.Steps)
	}
	if plan.LMCfg != 2.5 {
		t.Fatalf("lm_cfg 应夹紧到 2.5，实际 %v", plan.LMCfg)
	}
	if plan.LMTopK != 100 {
		t.Fatalf("lm_top_k 应夹紧到 100，实际 %d", plan.LMTopK)
	}
	if plan.DitCfg != 1.0 {
		t.Fatalf("dit_cfg 应夹紧到 1.0，实际 %v", plan.DitCfg)
	}
	if plan.PeakClip != 50 {
		t.Fatalf("peak_clip 应夹紧到 50，实际 %d", plan.PeakClip)
	}
	if plan.Seed != -1 {
		t.Fatalf("负 seed 应回退为 -1，实际 %d", plan.Seed)
	}
}

// TestFallbackPlanProducesLines 模型失败时的兜底蓝图仍要有可解析的歌词；纯演唱不产出分镜。
func TestFallbackPlanProducesLines(t *testing.T) {
	instruction := "写一首关于雨夜思念的歌"
	plan := normalizePlan(fallbackPlan(instruction), instruction)
	if plan.Mode != modeSong {
		t.Fatalf("没有画面要求的写歌需求应为纯演唱，实际 %q", plan.Mode)
	}
	if len(plan.Lines) == 0 {
		t.Fatal("兜底蓝图应产出歌词正文行")
	}
	if len(plan.Shots) != 0 {
		t.Fatalf("纯演唱不应产出分镜，实际 %d 幅", len(plan.Shots))
	}
	if plan.Caption == "" || plan.Title == "" {
		t.Fatal("兜底蓝图应有曲名与音乐描述")
	}
}

// TestNormalizeMode 按需求关键词判断创作形态，不默认升级为 MV。
func TestNormalizeMode(t *testing.T) {
	cases := []struct {
		name        string
		instruction string
		shots       []shotPlan
		want        string
	}{
		{"写歌默认纯演唱", "写一首温柔的民谣", nil, modeSong},
		{"明确 MV", "把这首歌做成带分镜的 MV", nil, modeMV},
		{"提到画面", "做一支有画面的音乐短片", nil, modeMV},
		{"纯音乐", "来一段无人声的钢琴纯音乐", nil, modeInstrumental},
		{"器乐优先于画面", "做一段器乐背景音乐，不要分镜", nil, modeInstrumental},
		{"模型给了分镜但需求是纯音乐", "来一段纯音乐", []shotPlan{{Line: 1, Prompt: "x"}}, modeInstrumental},
		{"模型显式指定", "随便", nil, modeSong},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := ""
			if tc.name == "模型显式指定" {
				raw = modeSong
			}
			plan := normalizePlan(mvPlan{
				Mode:     raw,
				Title:    "测试",
				Caption:  "test caption",
				Lyrics:   "[verse]\n一句歌词\n",
				Duration: 60,
				Shots:    tc.shots,
			}, tc.instruction)
			if plan.Mode != tc.want {
				t.Fatalf("mode: want %q got %q", tc.want, plan.Mode)
			}
			if plan.Mode != modeMV && len(plan.Shots) != 0 {
				t.Fatalf("%s 不应保留分镜，实际 %d 幅", plan.Mode, len(plan.Shots))
			}
		})
	}
}

// TestInstrumentalPlanClearsLyrics 纯音乐不展示歌词，但交给原生层的歌词不能为空。
func TestInstrumentalPlanClearsLyrics(t *testing.T) {
	plan := normalizePlan(mvPlan{
		Title:    "夜航",
		Caption:  "A calm piano piece",
		Lyrics:   "[verse]\n不该出现的歌词\n",
		Duration: 60,
	}, "来一段无人声的纯音乐")

	if plan.Mode != modeInstrumental {
		t.Fatalf("应为纯音乐，实际 %q", plan.Mode)
	}
	if len(plan.Lines) != 0 {
		t.Fatalf("纯音乐不应有歌词正文行，实际 %d 行", len(plan.Lines))
	}
	if plan.Lyrics != instrumentalLyrics {
		t.Fatalf("纯音乐应使用结构标签占位，实际 %q", plan.Lyrics)
	}
	if !mentionsInstrumental(plan.Caption) {
		t.Fatalf("纯音乐的音乐描述应包含 instrumental/no vocals：%q", plan.Caption)
	}
}
