package Musician

// plan.go 创作蓝图：解析模型输出、兜底方案、歌词分行与时间轴对齐。
//
// 时间轴不依赖模型给出时间戳：先用强制对齐校准每行真实起唱点与演唱结束，
// 校准不可用时退回「歌词行序 + 每行字词权重」的比例分配。
// 分镜只绑定歌词正文行号，页面按行起点换算出各自的显示区间，
// 因此分镜与歌词位置一一对应，不会随机轮播，也不会串进相邻分镜的区间。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
)

// sectionTagPattern 匹配独占一行的结构标签。
var sectionTagPattern = regexp.MustCompile(`^\[([^\]]+)\]$`)

// defaultCaption 兜底英文音乐描述（仅当模型蓝图生成失败时使用）。
const defaultCaption = "A cinematic Chinese pop song with warm piano, airy strings, soft synth pads and a clear lead vocal, emotional build into a luminous chorus, polished production."

// parsePlan 从模型回复里截取 JSON 对象并解析。
func parsePlan(text string) (mvPlan, error) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return mvPlan{}, fmt.Errorf("创作蓝图里没有 JSON 对象")
	}
	var plan mvPlan
	if err := json.Unmarshal([]byte(text[start:end+1]), &plan); err != nil {
		return mvPlan{}, fmt.Errorf("创作蓝图 JSON 解析失败：%w", err)
	}
	return plan, nil
}

// fallbackPlan 模型不可用时的兜底蓝图：保留需求主题，保证链路仍能产出 MV。
func fallbackPlan(instruction string) mvPlan {
	return mvPlan{
		Title:    fallbackTitle(instruction),
		Caption:  defaultCaption,
		Lyrics:   fallbackLyrics(instruction),
		Style:    defaultStyle,
		Mood:     defaultMood,
		Vocal:    defaultVocal,
		Summary:  "为这段需求写下的一首歌",
		Duration: defaultDuration,
		Steps:    defaultSteps,
		LMCfg:    defaultLMCfg,
		LMTopK:   defaultLMTopK,
		DitCfg:   defaultDitCfg,
		PeakClip: defaultPeakClip,
		Seed:     -1,
	}
}

// normalizePlan 清洗蓝图：补缺省值、确定创作形态、夹紧调参、解析歌词并为每行绑定分镜。
func normalizePlan(plan mvPlan, instruction string) mvPlan {
	plan.Title = strings.TrimSpace(plan.Title)
	if plan.Title == "" {
		plan.Title = fallbackTitle(instruction)
	}
	plan.Caption = strings.TrimSpace(plan.Caption)
	if plan.Caption == "" {
		plan.Caption = defaultCaption
	}
	plan.Mode = normalizeMode(plan.Mode, instruction, len(plan.Shots) > 0)

	if plan.Mode == modeInstrumental {
		// 纯音乐不展示歌词：原生要求歌词非空，用结构标签占位并清空正文行。
		plan.Lyrics = instrumentalLyrics
		plan.Lines = nil
		plan.Tail = 0
		if !mentionsInstrumental(plan.Caption) {
			plan.Caption = defaultInstrumentalCaption
		}
	} else {
		plan.Lyrics = strings.TrimSpace(plan.Lyrics)
		if plan.Lyrics == "" {
			plan.Lyrics = fallbackLyrics(instruction)
		}
		if !strings.Contains(plan.Lyrics, "[") {
			plan.Lyrics = "[verse]\n" + plan.Lyrics
		}
		lines, tail := parseLyrics(plan.Lyrics)
		if len(lines) == 0 {
			plan.Lyrics = fallbackLyrics(instruction)
			lines, tail = parseLyrics(plan.Lyrics)
		}
		plan.Lines = lines
		plan.Tail = tail
	}

	plan.Duration = resolveDuration(plan.Duration, instruction)
	plan.Steps = clampInt(plan.Steps, 20, 50, defaultSteps)
	plan.LMCfg = clampFloat(plan.LMCfg, 1.0, 2.5, defaultLMCfg)
	plan.LMTopK = clampInt(plan.LMTopK, 1, 100, defaultLMTopK)
	plan.DitCfg = clampFloat(plan.DitCfg, 1.0, 2.5, defaultDitCfg)
	plan.PeakClip = clampPeakClip(plan.PeakClip)
	if plan.Seed == 0 {
		plan.Seed = -1
	}
	if plan.Seed < -1 {
		plan.Seed = -1
	}
	if plan.Seed > 2147483647 {
		plan.Seed = 2147483647
	}

	if strings.TrimSpace(plan.Style) == "" {
		plan.Style = defaultStyle
	}
	if strings.TrimSpace(plan.Mood) == "" {
		plan.Mood = defaultMood
	}
	if strings.TrimSpace(plan.Vocal) == "" {
		plan.Vocal = defaultVocal
	}
	if strings.TrimSpace(plan.Summary) == "" {
		plan.Summary = "为这段需求写下的一首歌"
	}

	// 只有完整 MV 才需要人设与分镜；纯演唱与纯音乐一律不绘制画面。
	if plan.Mode == modeMV {
		plan.Cast = normalizeCast(plan.Cast)
		plan.Shots = normalizeShots(plan.Shots, plan, len(plan.Lines))
	} else {
		plan.Cast = nil
		plan.Shots = nil
	}
	return plan
}

// normalizeCast 清洗全片人物设定：去空、去重并保持模型给出的顺序。
func normalizeCast(raw []CastMember) []CastMember {
	out := make([]CastMember, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		name := strings.TrimSpace(item.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, CastMember{
			Name: name,
			Role: strings.TrimSpace(item.Role),
			Look: strings.TrimSpace(item.Look),
		})
	}
	return out
}

// normalizeMode 确定创作形态：模型显式给出时以模型为准，
// 否则按需求关键词判断，最后才按有无分镜回落。
func normalizeMode(raw, instruction string, hasShots bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case modeMV, "video", "音乐视频", "影像":
		return modeMV
	case modeSong, "vocal", "演唱", "歌曲", "纯演唱":
		return modeSong
	case modeInstrumental, "inst", "纯音乐", "无人声", "器乐", "伴奏":
		return modeInstrumental
	}
	// 「纯音乐 / 无人声」优先：即使模型顺手给了分镜，也不该强行走 MV。
	if mentionsInstrumental(instruction) {
		return modeInstrumental
	}
	if hasShots || mentionsMV(instruction) {
		return modeMV
	}
	return modeSong
}

// mentionsInstrumental 判断需求是否明确要求纯音乐 / 无人声。
func mentionsInstrumental(text string) bool {
	return containsAnyFold(text,
		"纯音乐", "无人声", "纯器乐", "器乐", "伴奏", "背景音乐", "instrumental", "no vocals")
}

// mentionsMV 判断需求是否明确要求分镜 / 画面 / 视频。
func mentionsMV(text string) bool {
	return containsAnyFold(text,
		"mv", "音乐视频", "分镜", "画面", "影像", "短片", "视频")
}

// containsAnyFold 大小写不敏感地判断文本是否包含任一关键词。
func containsAnyFold(text string, keywords ...string) bool {
	text = strings.ToLower(text)
	for _, keyword := range keywords {
		if strings.Contains(text, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

// parseLyrics 把带结构标签的歌词拆成正文行，并记录每行前的器乐段权重。
// 返回正文行与末尾器乐段（outro / instrumental）的权重。
func parseLyrics(lyrics string) ([]lyricLine, float64) {
	var lines []lyricLine
	section := ""
	pendingLead := 0.0
	lastShownSection := ""

	for _, raw := range strings.Split(lyrics, "\n") {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		// 独占一行的结构标签
		if m := sectionTagPattern.FindStringSubmatch(text); m != nil {
			section = strings.ToLower(strings.TrimSpace(m[1]))
			continue
		}
		// 行首标签 + 同行正文，如 "[chorus] 让星海替我们告白"
		if strings.HasPrefix(text, "[") {
			if idx := strings.Index(text, "]"); idx > 0 {
				section = strings.ToLower(strings.TrimSpace(text[1:idx]))
				text = strings.TrimSpace(text[idx+1:])
				if text == "" {
					continue
				}
			}
		}

		line := lyricLine{
			Index:        len(lines) + 1,
			Text:         text,
			Section:      section,
			SectionLabel: sectionLabel(section),
			Lead:         pendingLead,
			Weight:       lineWeight(text),
		}
		pendingLead = 0
		if section != "" && section != lastShownSection {
			line.ShowSection = true
			lastShownSection = section
		}
		lines = append(lines, line)
	}
	return lines, pendingLead
}

// sectionLead 器乐结构段实际占用的秒数；演唱段标签不额外占时。
//
// 不能按整曲时长比例分配：Music 3 的前奏 / 间奏 / 尾声由结构标签驱动，
// 长度基本固定（60 秒的曲子实测前奏约 16 秒、尾声约 10 秒），并不会随目标
// 时长线性放大。按权重比例分配会把长曲的器乐段撑到几分钟，歌词整段错位。
func sectionLead(tag string) float64 {
	switch tag {
	case "intro", "前奏":
		return 16
	case "prelude", "序":
		return 8
	case "instrumental", "interlude", "solo", "break", "间奏", "独奏":
		return 12
	case "outro", "尾声":
		return 10
	default:
		return 0
	}
}

// sectionLabel 结构段的中文展示名。
func sectionLabel(section string) string {
	switch section {
	case "intro", "前奏":
		return "前奏"
	case "prelude", "序":
		return "序"
	case "verse", "主歌":
		return "主歌"
	case "pre-chorus", "prechorus", "预副歌":
		return "预副歌"
	case "chorus", "副歌":
		return "副歌"
	case "bridge", "桥段":
		return "桥段"
	case "hook", "记忆点":
		return "记忆点"
	case "instrumental", "interlude", "solo", "break", "间奏", "独奏":
		return "间奏"
	case "outro", "尾声":
		return "尾声"
	default:
		return section
	}
}

// lineWeight 估算一行歌词的演唱权重：汉字按字计，拉丁文按词计。
func lineWeight(text string) float64 {
	cjk := 0
	words := 0
	inWord := false
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			cjk++
			inWord = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if !inWord {
				words++
				inWord = true
			}
		default:
			inWord = false
		}
	}
	weight := float64(cjk) + float64(words)*1.6
	if weight < 2 {
		weight = 2
	}
	return weight
}

// durationRequestPattern 需求里明确写出的时长（数字 + 单位）。
var durationRequestPattern = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(分钟|分|秒|min|m|s)`)

// cnDigit 常见中文数字的单字值（需求里「三分钟」这类写法也要认）。
var cnDigit = map[rune]float64{
	'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5,
	'六': 6, '七': 7, '八': 8, '九': 9, '十': 10, '半': 0.5,
}

// resolveDuration 目标时长：需求明确写了时长就按需求，否则固定 300 秒，
// 模型自己写的更短数值不采纳（非必要不缩短）；上限取 Music 3 的 360 秒。
func resolveDuration(raw float64, instruction string) float64 {
	if requested, ok := requestedDuration(instruction); ok {
		return clampFloat(requested, minDuration, maxDuration, defaultDuration)
	}
	if raw < defaultDuration {
		raw = defaultDuration
	}
	return clampFloat(raw, defaultDuration, maxDuration, defaultDuration)
}

// requestedDuration 从需求文本里读出明确时长（秒）。
// 只认「数字 + 时间单位」或「单个中文数字 + 时间单位」，避免误把
// 「三段」「第二首」当成时长。
func requestedDuration(instruction string) (float64, bool) {
	text := strings.ToLower(instruction)
	if m := durationRequestPattern.FindStringSubmatch(text); m != nil {
		value, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, false
		}
		switch m[2] {
		case "分钟", "分", "min", "m":
			value *= 60
		}
		return value, true
	}
	runes := []rune(instruction)
	for i := 0; i+1 < len(runes); i++ {
		value, ok := cnDigit[runes[i]]
		if !ok {
			continue
		}
		unit := string(runes[i+1])
		switch {
		case strings.HasPrefix(unit, "分"):
			return value * 60, true
		case strings.HasPrefix(unit, "秒"):
			return value, true
		}
	}
	return 0, false
}

// applyAlignedTimeline 用 ASR 校准出的每行起点与演唱结束时间覆盖时间轴。
func applyAlignedTimeline(lines []lyricLine, starts []float64, vocalEnd float64) {
	if len(starts) != len(lines) {
		return
	}
	for i := range lines {
		lines[i].Start = starts[i]
		if i+1 < len(lines) {
			lines[i].End = starts[i+1]
		} else {
			lines[i].End = vocalEnd
		}
		if lines[i].End < lines[i].Start {
			lines[i].End = lines[i].Start
		}
	}
}

// buildTimeline 按歌词字词权重把整曲时长分配给每一行。
//
// 这是校准失败时的兜底：对齐成功时由 applyAlignedTimeline 覆盖。
func buildTimeline(lines []lyricLine, duration float64) {
	if duration <= 0 || len(lines) == 0 {
		return
	}
	vocal := 0.0
	for _, line := range lines {
		vocal += line.Weight
	}
	if vocal <= 0 {
		vocal = float64(len(lines))
	}
	scale := duration / vocal
	cursor := 0.0
	for i := range lines {
		start := cursor
		cursor += lines[i].Weight * scale
		end := cursor
		if start > duration {
			start = duration
		}
		if end > duration {
			end = duration
		}
		if end < start {
			end = start
		}
		lines[i].Start = start
		lines[i].End = end
	}
}

// normalizeShots 清洗分镜：行号夹紧、去重、按行排序并补齐兜底分镜。
func normalizeShots(shots []shotPlan, plan mvPlan, lineCount int) []shotPlan {
	if lineCount <= 0 {
		return nil
	}
	cleaned := make([]shotPlan, 0, len(shots))
	seen := make(map[int]bool, len(shots))
	for _, shot := range shots {
		line := shot.Line
		if line < 1 {
			line = 1
		}
		if line > lineCount {
			line = lineCount
		}
		if seen[line] {
			continue
		}
		prompt := strings.TrimSpace(shot.Prompt)
		if prompt == "" {
			prompt = fallbackShotPrompt(plan, line)
		}
		style := strings.TrimSpace(shot.Style)
		if style == "" {
			style = plan.Style
		}
		seen[line] = true
		cleaned = append(cleaned, shotPlan{Line: line, Prompt: prompt, Style: style})
	}
	sort.SliceStable(cleaned, func(i, j int) bool { return cleaned[i].Line < cleaned[j].Line })
	if len(cleaned) == 0 {
		cleaned = fallbackShots(plan, lineCount)
	}
	if len(cleaned) > maxShots {
		cleaned = cleaned[:maxShots]
	}
	return cleaned
}

// fallbackShots 没有可用分镜脚本时，按歌词行均匀取四幅。
func fallbackShots(plan mvPlan, lineCount int) []shotPlan {
	if lineCount <= 0 {
		return nil
	}
	count := 4
	if lineCount < count {
		count = lineCount
	}
	shots := make([]shotPlan, 0, count)
	for i := 0; i < count; i++ {
		line := 1 + i*lineCount/count
		shots = append(shots, shotPlan{
			Line:   line,
			Prompt: fallbackShotPrompt(plan, line),
			Style:  plan.Style,
		})
	}
	return shots
}

// fallbackShotPrompt 用音乐描述与该行歌词拼出兜底画面描述。
func fallbackShotPrompt(plan mvPlan, line int) string {
	text := ""
	if line >= 1 && line <= len(plan.Lines) {
		text = strings.TrimSpace(plan.Lines[line-1].Text)
	}
	prompt := strings.TrimSpace(plan.Caption)
	if text != "" {
		if prompt != "" {
			prompt += ", "
		}
		prompt += "cinematic still illustrating the lyric: " + text
	}
	if !strings.Contains(strings.ToLower(prompt), "no text") {
		prompt += ", no text, no subtitle, no watermark, cinematic 16:9 still"
	}
	return prompt
}

// fallbackTitle 从需求里取第一个短句作为曲名。
func fallbackTitle(instruction string) string {
	text := strings.TrimSpace(instruction)
	if idx := strings.IndexAny(text, "\r\n"); idx >= 0 {
		text = strings.TrimSpace(text[:idx])
	}
	text = strings.Trim(text, " \t，。！？；：,.!?;:、\"'“”‘’《》")
	runes := []rune(text)
	if len(runes) > 24 {
		text = string(runes[:24])
	}
	if text == "" {
		text = "未命名 MV"
	}
	return text
}

// fallbackLyrics 把需求拆成可唱的分句；分句不足时用一段通用歌词兜底。
func fallbackLyrics(instruction string) string {
	clauses := splitClauses(instruction)
	if len(clauses) >= 4 {
		mid := (len(clauses) + 1) / 2
		var builder strings.Builder
		builder.WriteString("[verse]\n")
		for _, clause := range clauses[:mid] {
			builder.WriteString(clause)
			builder.WriteString("\n")
		}
		builder.WriteString("[chorus]\n")
		for _, clause := range clauses[mid:] {
			builder.WriteString(clause)
			builder.WriteString("\n")
		}
		return strings.TrimSpace(builder.String())
	}
	return strings.Join([]string{
		"[intro]",
		"[verse]",
		"月光沿着窗台落下",
		"风把未说完的话吹散",
		"[chorus]",
		"让星光替我回答",
		"穿过人海也要抵达",
		"[outro]",
		"在黎明之前轻轻唱吧",
	}, "\n")
}

// splitClauses 按中英文标点与换行拆分需求短句。
func splitClauses(text string) []string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '，', '。', '！', '？', '；', '：', '、', '\n', '\r', ',', '.', '!', '?', ';', ':':
			return true
		}
		return false
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		clause := strings.TrimSpace(field)
		if len([]rune(clause)) >= 2 {
			out = append(out, clause)
		}
	}
	return out
}

// clampFloat 缺省值回退并夹紧到区间。
func clampFloat(value, lo, hi, def float64) float64 {
	if value <= 0 {
		return def
	}
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

// clampInt 缺省值回退并夹紧到区间。
func clampInt(value, lo, hi, def int) int {
	if value <= 0 {
		return def
	}
	if value < lo {
		return lo
	}
	if value > hi {
		return hi
	}
	return value
}

// clampPeakClip 峰值裁剪允许 0，缺省时回退默认值。
func clampPeakClip(value int) int {
	if value == 0 {
		return defaultPeakClip
	}
	if value < 0 {
		return 0
	}
	if value > 50 {
		return 50
	}
	return value
}

// lyricTexts 返回歌词正文行，供导出与结果展示。
func lyricTexts(lines []lyricLine) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, line.Text)
	}
	return out
}

// timelineLines 把解析后的歌词行转成下发给前端的带时间轴歌词。
// 纯音乐没有歌词行，返回空切片（前端据此不渲染歌词区）。
func timelineLines(lines []lyricLine) []lyricsync.Line {
	out := make([]lyricsync.Line, 0, len(lines))
	for _, line := range lines {
		out = append(out, lyricsync.Line{Text: line.Text, Start: line.Start, End: line.End})
	}
	return out
}

// calibrateLyrics 校准歌词时间轴：强制对齐取真实起唱点，失败退回字词权重估算。
//
// 整曲生成完成后调用一次，纯演唱与 MV 共用同一份结果：MV 页面与聊天卡片
// 展示的歌词时间必须同源，否则同一首歌在两处会唱到不同位置。
func calibrateLyrics(ctx context.Context, plan mvPlan, trackPath string, duration float64) bool {
	if plan.Mode == modeInstrumental || len(plan.Lines) == 0 {
		return false
	}
	if starts, vocalEnd, ok := lyricsync.Align(ctx, trackPath, lyricTexts(plan.Lines)); ok {
		applyAlignedTimeline(plan.Lines, starts, vocalEnd)
		logger.Info(module, "["+roleLabel+"] 歌词时间轴已校准：首行 %.2fs，演唱结束 %.2fs", starts[0], vocalEnd)
		return true
	}
	buildTimeline(plan.Lines, duration)
	logger.Warn(module, "["+roleLabel+"] 歌词时间轴未校准，退回按字词权重估算")
	return false
}

// describePlan 生成推送卡片的一行描述。
func describePlan(plan mvPlan, duration float64, shotCount int) string {
	parts := make([]string, 0, 5)
	if style := strings.TrimSpace(plan.Style); style != "" {
		parts = append(parts, "风格 "+style)
	}
	if mood := strings.TrimSpace(plan.Mood); mood != "" {
		parts = append(parts, "情绪 "+mood)
	}
	if plan.Mode != modeInstrumental {
		if vocal := strings.TrimSpace(plan.Vocal); vocal != "" {
			parts = append(parts, vocal)
		}
	}
	parts = append(parts, formatDuration(duration))
	switch plan.Mode {
	case modeMV:
		parts = append(parts, fmt.Sprintf("%d 幅分镜", shotCount))
	case modeInstrumental:
		parts = append(parts, "纯音乐")
	default:
		parts = append(parts, "纯演唱")
	}
	return strings.Join(parts, " · ")
}

// buildSummary 生成回传给对话者的作品介绍。
func buildSummary(plan mvPlan, duration float64, shotCount int, shotErr error) string {
	switch plan.Mode {
	case modeInstrumental:
		return fmt.Sprintf(
			"月华完成了一首纯音乐《%s》：整曲 %s，音频已推送给用户，可以直接播放。",
			plan.Title, formatDuration(duration),
		)
	case modeSong:
		return fmt.Sprintf(
			"月华唱了一首《%s》：整曲 %s，歌词 %d 行，音频已推送给用户，可以直接播放。",
			plan.Title, formatDuration(duration), len(plan.Lines),
		)
	}
	summary := fmt.Sprintf(
		"月华完成了音乐 MV《%s》：整曲 %s，歌词 %d 行，分镜 %d 幅，音频、歌词与画面已按时间轴逐段绑定成一份可直接播放的 MV 页面。",
		plan.Title, formatDuration(duration), len(plan.Lines), shotCount,
	)
	if shotErr != nil {
		summary += " 部分分镜未能绘制，页面已沿用相邻画面。"
	}
	return summary
}

// formatDuration 把秒数格式化为 m:ss。
func formatDuration(seconds float64) string {
	total := int(math.Round(seconds))
	if total < 0 {
		total = 0
	}
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}
