package Musician

// agent.go 音乐创作智能体：需求 → 形态与调参蓝图 → MiniMax Music 3 整曲。
// 演唱到此结束；只有音乐 MV 才继续 → 分镜画面 → 拼接 HTML。
//
// 本包只保留提示词、蓝图清洗、时间轴对齐与 MV 编排；
// 整曲生成由 selenode_runtime/musicgen 承担，分镜绘制由宿主注入的 ImageHook 承担。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/SelenodeRuntime/musicgen"
)

// Perform 完成一次音乐创作：演唱（song）或音乐 MV（mv）。
// 分段创作（曲式 → 歌词 → 人设 → 分镜）→ 整曲 → 音乐 MV 分镜 → HTML 页面；
// 演唱模式在整曲与歌词时间轴完成后直接交付。
//
// 分段创作的意义在于体量：300 秒的曲子需要 40 行以上的歌词才唱得满，
// 单次调用写不满就只能在两分钟处收尾（见 stage.go 的说明）。
func Perform(ctx context.Context, instruction, mode string) (result Result, err error) {
	defer func() { recordRun(instruction, result, err) }()
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return Result{}, fmt.Errorf("音乐创作需求不能为空")
	}
	mode, err = resolveMode(mode)
	if err != nil {
		return Result{}, err
	}

	plan, planErr := composePlan(ctx, instruction, mode)
	if planErr != nil {
		logger.Warn(module, "["+roleLabel+"] 分段创作失败，改用单次蓝图: %v", planErr)
		if legacy, legacyErr := planMV(ctx, instruction, mode); legacyErr == nil {
			plan = legacy
		} else {
			logger.Warn(module, "["+roleLabel+"] 创作蓝图生成失败，改用兜底方案: %v", legacyErr)
			plan = fallbackPlan(instruction, mode)
		}
	}
	plan.Mode = mode
	plan = normalizePlan(plan, instruction)
	if len(plan.Lines) == 0 {
		return Result{}, fmt.Errorf("歌词解析为空，无法生成歌曲")
	}
	logger.Info(module, "["+roleLabel+"] 创作蓝图（%s）：%s · %d 行歌词 · %d 幅分镜 · %.0f 秒",
		plan.Mode, plan.Title, len(plan.Lines), len(plan.Shots), plan.Duration)

	// MV 需要作品目录放分镜；演唱只落一个单曲文件，不建目录。
	folder := ""
	audioName := ""
	if plan.Mode == ModeMV {
		folder = prepareOutputFolder(plan.Title)
	} else {
		audioName = prepareAudioName(plan.Title)
	}

	audio, err := musicgen.Generate(ctx, musicgen.Request{
		Caption:  plan.Caption,
		Lyrics:   plan.Lyrics,
		Duration: plan.Duration,
		Steps:    plan.Steps,
		Seed:     plan.Seed,
		LMCfg:    plan.LMCfg,
		LMTopK:   plan.LMTopK,
		DitCfg:   plan.DitCfg,
		PeakClip: plan.PeakClip,
		Folder:   folder,
		Name:     audioName,
	})
	if err != nil {
		logger.Error(module, "["+roleLabel+"] 整曲生成失败: %v", err)
		return Result{}, fmt.Errorf("整曲生成失败：%w", err)
	}
	logger.Info(module, "["+roleLabel+"] 整曲完成：%.1f 秒 → %s", audio.Duration, audio.RelPath)

	// 歌词与整曲一起交付：先按真实演唱位置校准时间轴，再决定是否继续画分镜。
	// 演唱同样需要对时，否则前端只能把静态文本滚动播放。
	calibrated := calibrateLyrics(ctx, plan, audio.TrackPath, audio.Duration)

	// 演唱到此为止：只交付音频，不绘制分镜，也不生成 MV 页面。
	if plan.Mode != ModeMV {
		logger.Info(module, "["+roleLabel+"] %s 完成：%s", plan.Mode, plan.Title)
		return Result{
			Title:         plan.Title,
			Mode:          plan.Mode,
			Description:   describePlan(plan, audio.Duration, 0),
			Duration:      audio.Duration,
			AudioURL:      audio.URL,
			Lyrics:        lyricTexts(plan.Lines),
			LyricTimeline: timelineLines(plan.Lines),
			Summary:       buildSummary(plan, audio.Duration, 0, nil),
		}, nil
	}

	shots, shotErr := paintShots(ctx, plan, folder)
	if shotErr != nil && len(shots) == 0 {
		logger.Error(module, "["+roleLabel+"] 分镜全部失败: %v", shotErr)
		return Result{}, shotErr
	}
	if shotErr != nil {
		logger.Warn(module, "["+roleLabel+"] 分镜部分失败: %v", shotErr)
	}

	doc, err := writeMV(plan, audio, shots, folder, calibrated)
	if err != nil {
		logger.Error(module, "["+roleLabel+"] MV 页面生成失败: %v", err)
		return Result{}, err
	}

	handles := make([]string, 0, 1)
	if strings.TrimSpace(doc.Handle) != "" {
		handles = append(handles, doc.Handle)
	}
	logger.Info(module, "["+roleLabel+"] MV 完成：%s（%d 幅分镜）", doc.Rel, len(shots))

	return Result{
		Title:         plan.Title,
		Mode:          plan.Mode,
		Description:   describePlan(plan, audio.Duration, len(shots)),
		Duration:      audio.Duration,
		AudioURL:      audio.URL,
		MVURL:         "/file/read/" + doc.Rel,
		MVPath:        doc.Rel,
		MVHandle:      doc.Handle,
		Handles:       handles,
		Lyrics:        lyricTexts(plan.Lines),
		LyricTimeline: timelineLines(plan.Lines),
		ShotCount:     len(shots),
		Summary:       buildSummary(plan, audio.Duration, len(shots), shotErr),
	}, nil
}
