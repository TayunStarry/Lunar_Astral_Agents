package Musician

// stage_plan.go 分段创作的清洗与提示词拼装：曲式分段的标准化、行数目标、
// 以及把需求 + 曲式 + 已写歌词压成各段能看懂的一段说明。

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// modeLabel 创作模式的中文说明。
func modeLabel(mode string) string {
	if mode == ModeMV {
		return "音乐 MV，后续需要人设与分镜"
	}
	return "演唱歌曲，只有歌词与整曲，无分镜"
}

// unmarshalObject 从模型回复里截取第一个 JSON 对象并解析。
func unmarshalObject(text string, out any) error {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return fmt.Errorf("回复里没有 JSON 对象")
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), out); err != nil {
		return err
	}
	return nil
}

// lyricLineTarget 按整曲时长反推需要多少行歌词（器乐段不占行）。
func lyricLineTarget(duration float64) int {
	if duration <= 0 {
		duration = defaultDuration
	}
	// 去掉前奏与尾声这类固定长度的器乐段后再均摊。
	vocal := duration - sectionLead("intro") - sectionLead("outro")
	if vocal < duration-40 {
		vocal = duration - 40
	}
	if vocal < 20 {
		vocal = 20
	}
	lines := max(int(math.Round(vocal/lyricSecondsPerLine)), minLyricLines)
	if lines > maxLyricLines {
		lines = maxLyricLines
	}
	return lines
}

// shotTarget 按整曲时长决定分镜数量。
func shotTarget(duration float64) int {
	if duration <= 0 {
		duration = defaultDuration
	}
	count := int(math.Round(duration / shotSeconds))
	if count < minShots {
		count = minShots
	}
	if count > maxShots {
		count = maxShots
	}
	return count
}

// defaultSections 曲式大纲缺失时的标准曲式：主副歌交替 + 桥段 + 尾声，
// 行数按目标行数分配，保证 300 秒的曲子有足够长的演唱体量。
func defaultSections(duration float64) []songSection {
	target := lyricLineTarget(duration)
	if target < 24 {
		return []songSection{
			{Name: "intro"},
			{Name: "verse", Lines: target / 2},
			{Name: "chorus", Lines: target - target/2},
			{Name: "outro"},
		}
	}
	// 24 行以上按 10/8/10/8/8/8 的比例铺开，尾段兜住差数。
	weights := []struct {
		name  string
		share int
	}{
		{"verse", 9}, {"chorus", 7}, {"verse", 9}, {"chorus", 7}, {"bridge", 7}, {"chorus", 7},
	}
	base := []songSection{{Name: "intro"}}
	shares := 0
	for _, item := range weights {
		shares += item.share
	}
	used := 0
	for _, item := range weights {
		lines := target * item.share / shares
		if lines < 2 {
			lines = 2
		}
		base = append(base, songSection{Name: item.name, Lines: lines})
		used += lines
	}
	// 差数补到最后一个副歌，避免每段都被取整截掉一行。
	if diff := target - used; diff != 0 {
		for i := len(base) - 1; i >= 0; i-- {
			if base[i].Name == "chorus" {
				base[i].Lines += diff
				break
			}
		}
	}
	base = append(base, songSection{Name: "outro"})
	return base
}

// normalizeSections 清洗曲式分段：去空、补默认曲式、把器乐段行数清零，
// 并按目标行数比例修正模型给的行数。
func normalizeSections(sections []songSection, duration float64) []songSection {
	if duration <= 0 {
		duration = defaultDuration
	}
	cleaned := make([]songSection, 0, len(sections))
	for _, section := range sections {
		name := strings.ToLower(strings.TrimSpace(section.Name))
		if name == "" {
			continue
		}
		lines := section.Lines
		if sectionLead(name) > 0 {
			lines = 0
		}
		if lines < 0 {
			lines = 0
		}
		cleaned = append(cleaned, songSection{
			Name:  name,
			Lines: lines,
			Brief: strings.TrimSpace(section.Brief),
		})
	}
	if len(cleaned) == 0 {
		return defaultSections(duration)
	}
	// 器乐段全给 0 行、演唱段全给 0 行（模型只写标签没写行数）时按默认曲式补齐。
	total := 0
	for _, section := range cleaned {
		total += section.Lines
	}
	if total <= 0 {
		if len(cleaned) == 0 {
			return defaultSections(duration)
		}
		// 保留模型给的段名与顺序，只把行数按目标均摊。
		target := lyricLineTarget(duration)
		vocalSections := 0
		for _, section := range cleaned {
			if sectionLead(section.Name) == 0 {
				vocalSections++
			}
		}
		if vocalSections == 0 {
			return defaultSections(duration)
		}
		per := target / vocalSections
		extra := target - per*vocalSections
		for i := range cleaned {
			if sectionLead(cleaned[i].Name) > 0 {
				continue
			}
			cleaned[i].Lines = per
			if extra > 0 {
				cleaned[i].Lines++
				extra--
			}
		}
		return cleaned
	}
	return cleaned
}

// sectionsLines 统计曲式里的正文行数合计。
func sectionsLines(sections []songSection) int {
	total := 0
	for _, section := range sections {
		if sectionLead(section.Name) > 0 {
			continue
		}
		total += section.Lines
	}
	return total
}

// splitSections 把曲式按行数对半切成若干批（默认两批）：每批单独一次调用。
func splitSections(sections []songSection) [][]songSection {
	if len(sections) == 0 {
		return [][]songSection{defaultSections(defaultDuration)}
	}
	parts := max(lyricHalfSplit, 2)
	total := sectionsLines(sections)
	if total <= 0 {
		return [][]songSection{sections}
	}
	buckets := make([][]songSection, parts)
	per := (total + parts - 1) / parts
	index, used := 0, 0
	for _, section := range sections {
		// 批边界只在演唱段之间切：器乐段跟着前一批，避免把结构切断。
		if used >= per*(index+1) && index < parts-1 {
			index++
		}
		buckets[index] = append(buckets[index], section)
		used += section.Lines
	}
	// 空批合并到前一列，避免发一次只有标签的请求。
	out := make([][]songSection, 0, parts)
	for _, bucket := range buckets {
		if len(bucket) == 0 {
			continue
		}
		out = append(out, bucket)
	}
	if len(out) == 0 {
		return [][]songSection{sections}
	}
	return out
}

// outlineRequest 曲式设计的用户消息：需求 + 显式创作模式 + 硬性行数目标。
func outlineRequest(instruction string, duration float64, mode string) string {
	var builder strings.Builder
	builder.WriteString("创作需求：\n")
	builder.WriteString(strings.TrimSpace(instruction))
	builder.WriteString("\n\n硬性约束：\n")
	fmt.Fprintf(&builder, "- 创作模式：%s（%s）。\n", mode, modeLabel(mode))
	fmt.Fprintf(&builder, "- 整曲时长 %d 秒（乐器模型硬上限 360 秒）。\n", int(duration))
	fmt.Fprintf(&builder, "- sections 里演唱段的 lines 合计必须接近 %d 行（正负 6 行）：一行大约唱 %0.1f 秒，行数不足整曲会在一两分钟处自然收尾。\n", lyricLineTarget(duration), lyricSecondsPerLine)
	builder.WriteString("- 器乐段（intro / instrumental / outro）的 lines 写 0，不要占演唱行数。\n")
	builder.WriteString("- 只输出一个 JSON 对象。")
	return builder.String()
}

// lyricRequest 歌词书写的用户消息：需求 + 全曲曲式 + 本批要写的段 + 已写好的部分。
func lyricRequest(instruction string, outline songOutline, batch []songSection, part, parts int) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "创作需求： %s\n\n", strings.TrimSpace(instruction))
	fmt.Fprintf(&builder, "曲名：%s｜风格：%s｜情绪：%s｜人声：%s\n", strings.TrimSpace(outline.Title), strings.TrimSpace(outline.Style), strings.TrimSpace(outline.Mood), strings.TrimSpace(outline.Vocal))
	if strings.TrimSpace(outline.Story) != "" {
		builder.WriteString("故事线：")
		builder.WriteString(strings.TrimSpace(outline.Story))
		builder.WriteString("\n")
	}
	builder.WriteString("\n全曲曲式：\n")
	for _, section := range outline.Sections {
		label := section.Name
		if section.Lines > 0 {
			fmt.Fprintf(&builder, "- [%s] %d 行：%s\n", label, section.Lines, section.Brief)
		} else {
			fmt.Fprintf(&builder, "- [%s]（器乐段，不写正文）\n", label)
		}
	}
	fmt.Fprintf(&builder, "\n本次只写第 %d/%d 批：\n", part, parts)
	for _, section := range batch {
		if sectionLead(section.Name) > 0 {
			fmt.Fprintf(&builder, "- [%s]（只写标签行，不写正文）\n", section.Name)
			continue
		}
		fmt.Fprintf(&builder, "- [%s] %d 行：%s\n", section.Name, section.Lines, section.Brief)
	}
	if part > 1 {
		builder.WriteString("\n上面的歌词是已经写好的部分：延续同一叙事、同一押韵与人称，不要重复已写过的意象。\n")
	}
	builder.WriteString("\n只输出歌词正文：结构标签单独成行，正文一行一句，不要编号、不要解释、不要空行以外的内容。")
	return builder.String()
}

// castRequest 人设设定的用户消息：需求 + 曲名风格 + 歌词全文。
func castRequest(instruction string, outline songOutline, lyrics string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "创作需求： %s\n\n曲名：%s｜风格：%s｜情绪：%s\n", strings.TrimSpace(instruction), strings.TrimSpace(outline.Title), strings.TrimSpace(outline.Style), strings.TrimSpace(outline.Mood))
	builder.WriteString("\n歌词全文：\n")
	builder.WriteString(lyrics)
	builder.WriteString("\n只输出一个 JSON 对象，字段 cast 为角色数组。")
	return builder.String()
}

// shotRequest 分镜设计的用户消息：需求 + 曲名风格 + 人设 + 歌词（带行号）。
func shotRequest(instruction string, outline songOutline, lyrics string, cast []CastMember) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "创作需求： %s\n\n曲名：%s｜风格：%s｜情绪：%s\n", strings.TrimSpace(instruction), strings.TrimSpace(outline.Title), strings.TrimSpace(outline.Style), strings.TrimSpace(outline.Mood))
	if len(cast) > 0 {
		builder.WriteString("\n全片人物设定：\n")
		for _, member := range cast {
			look := member.Look
			if strings.TrimSpace(look) == "" {
				look = "内置形象"
			}
			fmt.Fprintf(&builder, "- %s（%s）：%s\n", member.Name, member.Role, look)
		}
	}
	fmt.Fprintf(&builder, "\n歌词正文（按行号，共 %d 幅分镜需要锚点）：\n", shotTarget(outline.Duration))
	lines, _ := parseLyrics(lyrics)
	for _, line := range lines {
		fmt.Fprintf(&builder, "%d. %s\n", line.Index, line.Text)
	}
	fmt.Fprintf(&builder, "\n只输出一个 JSON 对象，字段 shots 为 %d 幅分镜；line 必须落在 1-%d 的正文行号上并严格递增。", shotTarget(outline.Duration), len(lines))
	return builder.String()
}
