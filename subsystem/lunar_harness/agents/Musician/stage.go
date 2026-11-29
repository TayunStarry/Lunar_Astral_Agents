package Musician

// stage.go 分阶段创作：曲式大纲 → 歌词（两次接续）→ 人设 → 分镜。
//
// 为什么拆：一次调用要同时写完「曲式 + 60 行歌词 + 人设 + 12 幅分镜」时，
// 模型会用压缩歌词来省 token——歌词只写十几天，Music 3 的 AR 段就在几十秒处自然收尾，
// 成品永远停在 1-2 分钟。拆段之后每段只做一件事：曲式按目标时长排满、
// 歌词分两次写满、人设与分镜各自独立，300 秒才真的能唱满。
//
// 每段用各自的智能体标识，引擎里各持一份「系统提示词 + 工具」的 KV 前缀快照；
// 歌词的第二次调用紧接第一次（提示词是第一次的原文 + 已写好的前半），
// 因此这一对调用在同一个现场 seq 上继续解码，不重算前半段。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// songSection 曲式中的一段：演唱段带行数，器乐段只带标签。
type songSection struct {
	// Name 结构标签：intro / verse / pre-chorus / chorus / bridge / instrumental / outro
	Name string `json:"name"`
	// Lines 这一段计划写几行正文（器乐段为 0）
	Lines int `json:"lines"`
	// Brief 这一段要讲的内容与情绪走向
	Brief string `json:"brief"`
}

// songOutline 曲式大纲：形态、曲式分段、音乐描述与调参。
type songOutline struct {
	Mode     string        `json:"mode"`
	Title    string        `json:"title"`
	Caption  string        `json:"caption"`
	Style    string        `json:"style"`
	Mood     string        `json:"mood"`
	Vocal    string        `json:"vocal"`
	Summary  string        `json:"summary"`
	Duration float64       `json:"duration"`
	Steps    int           `json:"steps"`
	LMCfg    float64       `json:"lm_cfg"`
	LMTopK   int           `json:"lm_top_k"`
	DitCfg   float64       `json:"dit_cfg"`
	PeakClip int           `json:"peak_clip"`
	Seed     int64         `json:"seed"`
	Story    string        `json:"story"`
	Sections []songSection `json:"sections"`
}

// castPlan 人设设定的回报。
type castPlan struct {
	Cast []CastMember `json:"cast"`
}

// shotScript 分镜脚本的回报。
type shotScript struct {
	Shots []shotPlan `json:"shots"`
}

// composePlan 分阶段产出完整蓝图；任一段失败都退回单次调用的兜底蓝图，
// 不因为多拆了几段就让整条链路挂掉。
func composePlan(ctx context.Context, instruction string) (mvPlan, error) {
	outline, err := planOutline(ctx, instruction)
	if err != nil {
		return mvPlan{}, err
	}
	plan := mvPlan{
		Mode:     outline.Mode,
		Title:    outline.Title,
		Caption:  outline.Caption,
		Style:    outline.Style,
		Mood:     outline.Mood,
		Vocal:    outline.Vocal,
		Summary:  outline.Summary,
		Duration: outline.Duration,
		Steps:    outline.Steps,
		LMCfg:    outline.LMCfg,
		LMTopK:   outline.LMTopK,
		DitCfg:   outline.DitCfg,
		PeakClip: outline.PeakClip,
		Seed:     outline.Seed,
	}
	// 纯音乐没有人声：曲式与歌词都不需要，直接交给整曲生成。
	if normalizeMode(outline.Mode, instruction, false) == modeInstrumental {
		plan.Mode = modeInstrumental
		return plan, nil
	}

	lyrics, lyricsErr := writeLyrics(ctx, instruction, outline)
	if lyricsErr != nil {
		logger.Warn(module, "[%s] 歌词分段书写失败，改用兜底歌词: %v", agentinfo.NameMusicLyricist, lyricsErr)
		lyrics = fallbackLyrics(instruction)
	}
	plan.Lyrics = lyrics

	if normalizeMode(outline.Mode, instruction, false) != modeMV {
		plan.Mode = modeSong
		return plan, nil
	}
	plan.Mode = modeMV

	cast, castErr := planCast(ctx, instruction, outline, lyrics)
	if castErr != nil {
		logger.Warn(module, "[%s] 人设设定失败，分镜改用通用人物描述: %v", agentinfo.NameMusicCast, castErr)
	}
	plan.Cast = cast

	shots, shotErr := planShots(ctx, instruction, outline, lyrics, cast)
	if shotErr != nil {
		logger.Warn(module, "[%s] 分镜设计失败，改用按歌词均匀取景: %v", agentinfo.NameMusicShot, shotErr)
	}
	plan.Shots = shots
	return plan, nil
}

// planOutline 第一段：曲式设计。
func planOutline(ctx context.Context, instruction string) (songOutline, error) {
	system, err := prompts.Read(architectPromptPath)
	if err != nil {
		return songOutline{}, err
	}
	duration := resolveDuration(0, instruction)
	request := outlineRequest(instruction, duration)
	reply, err := callStage(ctx, architectAgent, agentinfo.NameMusicArchitect, system, []chatMessage{
		{Role: "user", Content: request},
	})
	if err != nil {
		return songOutline{}, err
	}
	var outline songOutline
	if err := unmarshalObject(reply.Text, &outline); err != nil {
		return songOutline{}, fmt.Errorf("曲式大纲解析失败：%w", err)
	}
	outline.Sections = normalizeSections(outline.Sections, duration)
	return outline, nil
}

// writeLyrics 第二段：歌词分两批写，第二批接在第一批之后续写。
//
// 第一批的提示词原文会作为第二批提示词的前缀，配合同一个智能体标识，
// 引擎只需恢复前半段已生成的部分即可继续，不用重新理解一次曲式。
func writeLyrics(ctx context.Context, instruction string, outline songOutline) (string, error) {
	system, err := prompts.Read(lyricistPromptPath)
	if err != nil {
		return "", err
	}
	sections := normalizeSections(outline.Sections, outline.Duration)
	halves := splitSections(sections)
	messages := []chatMessage{
		{Role: "user", Content: lyricRequest(instruction, outline, halves[0], 1, len(halves))},
	}
	reply, err := callStage(ctx, lyricistAgent, agentinfo.NameMusicLyricist, system, messages)
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	builder.WriteString(strings.TrimSpace(reply.Text))
	builder.WriteString("\n")

	for i := 1; i < len(halves); i++ {
		messages = append(messages,
			chatMessage{Role: "assistant", Content: reply.Text},
			chatMessage{Role: "user", Content: lyricRequest(instruction, outline, halves[i], i+1, len(halves))},
		)
		reply, err = callStage(ctx, lyricistAgent, agentinfo.NameMusicLyricist, system, messages)
		if err != nil {
			// 后半段失败不算白写：保留前半段，让 normalizePlan 用现有歌词收尾。
			logger.Warn(module, "[%s] 第 %d/%d 段歌词失败，按已有歌词收尾: %v",
				agentinfo.NameMusicLyricist, i+1, len(halves), err)
			break
		}
		builder.WriteString(strings.TrimSpace(reply.Text))
		builder.WriteString("\n")
	}

	lyrics := strings.TrimSpace(builder.String())
	if lyrics == "" {
		return "", fmt.Errorf("歌词书写没有返回内容")
	}
	// 行数达不到目标的七成就是没写满：三百秒的曲子会被十几行歌词拖成两分钟。
	lines, _ := parseLyrics(lyrics)
	target := lyricLineTarget(outline.Duration)
	if len(lines) < target*7/10 {
		logger.Warn(module, "[%s] 歌词只写了 %d 行（目标 %d 行），长曲可能偏短",
			agentinfo.NameMusicLyricist, len(lines), target)
	}
	return lyrics, nil
}

// planCast 第三段：MV 全片人物设定。
func planCast(ctx context.Context, instruction string, outline songOutline, lyrics string) ([]CastMember, error) {
	system, err := prompts.Read(castPromptPath)
	if err != nil {
		return nil, err
	}
	reply, err := callStage(ctx, castAgent, agentinfo.NameMusicCast, system, []chatMessage{
		{Role: "user", Content: castRequest(instruction, outline, lyrics)},
	})
	if err != nil {
		return nil, err
	}
	var out castPlan
	if err := unmarshalObject(reply.Text, &out); err != nil {
		return nil, fmt.Errorf("人设 JSON 解析失败：%w", err)
	}
	cast := normalizeCast(out.Cast)
	if len(cast) == 0 {
		return nil, fmt.Errorf("人设设定没有给出可用角色")
	}
	return cast, nil
}

// planShots 第四段：分镜设计（按歌词正文行号锚定）。
func planShots(ctx context.Context, instruction string, outline songOutline, lyrics string, cast []CastMember) ([]shotPlan, error) {
	system, err := prompts.Read(shotPromptPath)
	if err != nil {
		return nil, err
	}
	reply, err := callStage(ctx, shotAgent, agentinfo.NameMusicShot, system, []chatMessage{
		{Role: "user", Content: shotRequest(instruction, outline, lyrics, cast)},
	})
	if err != nil {
		return nil, err
	}
	var out shotScript
	if err := unmarshalObject(reply.Text, &out); err != nil {
		return nil, fmt.Errorf("分镜 JSON 解析失败：%w", err)
	}
	if len(out.Shots) == 0 {
		return nil, fmt.Errorf("分镜设计没有给出镜头")
	}
	return out.Shots, nil
}

// callStage 一次分段调用：统一的重试、实况登记与角色标签。
func callStage(ctx context.Context, stage *agentbase.Agent, label string, system []byte, messages []chatMessage) (agentbase.Reply, error) {
	full := make([]chatMessage, 0, len(messages)+1)
	full = append(full, chatMessage{Role: "system", Content: string(system)})
	full = append(full, messages...)
	reply, err := stage.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: full,
		Extra: map[string]any{
			"chat_template_kwargs": map[string]any{"reasoning_strength": "low"},
		},
		Headers:     map[string]string{"X-Lunar-Role": label},
		InsecureTLS: true,
	}, agentbase.RetryOptions{
		MaxAttempts: retryAttempts,
		RetryLoop:   true,
		OnRetry: func(attempt int, retryErr error) {
			logger.Warn(module, "[%s] 输出陷入重复，已中断并重试（%d/%d）", label, attempt, retryAttempts-1)
		},
	})
	if err != nil {
		return agentbase.Reply{}, err
	}
	if strings.TrimSpace(reply.Text) == "" {
		return agentbase.Reply{}, fmt.Errorf("%s 没有返回内容", label)
	}
	return reply, nil
}
