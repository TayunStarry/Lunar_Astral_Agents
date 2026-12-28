package SearchSummarizer

// segment.go 长内容处理策略：内容画像、分段切分、标点截断与自动策略选择。
//
// 两种长内容策略：
//   - StrategySegment：按 token 预算分段，逐段提取摘要后对所有分段摘要做二次整合；
//   - StrategyTruncate：在标点符号位置把超长内容截断到单次预算内，再直接总结。
//
// 选择依据为内容特征（来源数、超限幅度、标题/段落结构），而不是固定字数。

import (
	"strings"
	"unicode"

	"LunarSubsystem/LunarHarness/internal/textutil"
)

// contentProfile 内容特征画像（用于自动适配长内容策略）。
type contentProfile struct {
	TotalTokens    int
	SourceCount    int
	HeadingCount   int
	ParagraphCount int
}

// buildDocument 把全部来源整理为带来源标记的统一长文。
// 来源标记使用「◆ 标签｜标题｜地址」，摘要模型据此区分不同页面并去重。
func buildDocument(sources []Source) string {
	var b strings.Builder
	for _, source := range sources {
		title := textutil.FirstNonEmpty(source.Title, source.URL, source.Label)
		label := textutil.FirstNonEmpty(source.Label, "来源")
		b.WriteString("◆ ")
		b.WriteString(label)
		if title != "" {
			b.WriteString("｜")
			b.WriteString(title)
		}
		if source.URL != "" {
			b.WriteString("｜")
			b.WriteString(source.URL)
		}
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(source.Text))
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// analyzeContent 生成内容画像（标题数、段落数、来源数与 token 估算）。
func analyzeContent(sources []Source, text string) contentProfile {
	profile := contentProfile{TotalTokens: estimateTokens(text)}
	for _, source := range sources {
		if strings.TrimSpace(source.Text) != "" {
			profile.SourceCount++
		}
	}
	for _, paragraph := range strings.Split(text, "\n\n") {
		trimmed := strings.TrimSpace(paragraph)
		if trimmed == "" {
			continue
		}
		profile.ParagraphCount++
		for _, line := range strings.Split(trimmed, "\n") {
			if isHeadingLine(strings.TrimSpace(line)) {
				profile.HeadingCount++
			}
		}
	}
	return profile
}

// isHeadingLine 判断一行是否像章节标题（Markdown 标题 / 第 N 章 / 数字编号 / 中文序号）。
// 含句末标点的长句视为正文，不计入标题特征。
func isHeadingLine(line string) bool {
	if line == "" || strings.ContainsAny(line, "。！？!?") {
		return false
	}
	if strings.HasPrefix(line, "#") {
		return true
	}
	for _, prefix := range []string{"第", "一、", "二、", "三、", "四、", "五、", "六、", "七、", "八、", "九、", "十、"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	runes := []rune(line)
	if len(runes) > 0 && unicode.IsDigit(runes[0]) {
		head := runes[:len(runes)]
		if len(head) > 4 {
			head = head[:4]
		}
		if strings.ContainsAny(string(head), ".、)）") {
			return true
		}
	}
	return false
}

// chooseStrategy 根据内容特征自动适配长内容处理策略。
func chooseStrategy(profile contentProfile, capacity Capacity) Strategy {
	if profile.TotalTokens <= capacity.SingleInputTokens {
		return StrategySingle
	}
	// 超过分段路径能承载的总量时，再做分段也放不进最终整合，只能标点截断后总结。
	if profile.TotalTokens > capacity.ChunkInputTokens*capacity.MaxSegments {
		return StrategyTruncate
	}
	// 多来源内容：截断会整段丢掉后面的来源，优先分段保留覆盖度。
	if profile.SourceCount > 1 {
		return StrategySegment
	}
	// 大幅超出单次预算：截断损失过大，走分段。
	if float64(profile.TotalTokens) >= float64(capacity.SingleInputTokens)*segmentPreferRatio {
		return StrategySegment
	}
	// 结构清晰的长文（标题与段落充分）：分段保留章节信息。
	if profile.HeadingCount >= structuredHeadingMin && profile.ParagraphCount >= structuredParaMin {
		return StrategySegment
	}
	// 略超单次预算且结构松散（如噪音较多的单页）：标点截断后直接总结，耗时更短。
	return StrategyTruncate
}

// planContent 生成内容策略规划；分段策略同时返回切分好的分段文本。
// 分段数量受上下文预算推导出的 MaxSegments 约束，超出时自动回退到截断策略。
func planContent(sources []Source, document string, capacity Capacity) (ContentPlan, []string) {
	profile := analyzeContent(sources, document)
	strategy := chooseStrategy(profile, capacity)
	plan := ContentPlan{
		Strategy:       strategy,
		TotalTokens:    profile.TotalTokens,
		SourceCount:    profile.SourceCount,
		HeadingCount:   profile.HeadingCount,
		ParagraphCount: profile.ParagraphCount,
	}
	if strategy != StrategySegment {
		return plan, nil
	}
	chunks := splitByTokenBudget(document, capacity.ChunkInputTokens)
	if len(chunks) == 0 {
		plan.Strategy = StrategyTruncate
		return plan, nil
	}
	if len(chunks) > capacity.MaxSegments {
		// 段落边界造成的碎片让段数超过最终整合上限：回退截断策略，保证不超出上下文。
		plan.Strategy = StrategyTruncate
		return plan, nil
	}
	plan.ChunkCount = len(chunks)
	return plan, chunks
}

// isSplitBreakRune 句读标点（切分与截断优先在这些位置断开）。
func isSplitBreakRune(r rune) bool {
	switch r {
	case '。', '！', '？', '；', '，', '、', '：', '…',
		'!', '?', ';', ',', ':', '.',
		'\n', '）', ')', '】', '」', '』', '》':
		return true
	}
	return false
}

// splitByTokenBudget 把长文按 token 预算切分为若干段。
//
// 优先按空行段落聚合，保证段落完整；单个段落超预算时按标点切分；
// 无标点可用时才按预算硬切。返回的每一段 token 估算均不超过 maxTokens。
func splitByTokenBudget(text string, maxTokens int) []string {
	text = strings.TrimSpace(text)
	if text == "" || maxTokens <= 0 {
		return nil
	}
	maxUnits := maxTokens * tokenUnitsPerToken
	if estimateTokenUnits(text) <= maxUnits {
		return []string{text}
	}

	paragraphs := strings.Split(text, "\n\n")
	chunks := make([]string, 0, len(paragraphs))
	var current strings.Builder
	currentUnits := 0
	sepUnits := estimateTokenUnits("\n\n")

	flush := func() {
		if current.Len() == 0 {
			return
		}
		if piece := strings.TrimSpace(current.String()); piece != "" {
			chunks = append(chunks, piece)
		}
		current.Reset()
		currentUnits = 0
	}
	appendPiece := func(piece string) {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			return
		}
		pieceUnits := estimateTokenUnits(piece)
		if pieceUnits > maxUnits {
			flush()
			chunks = append(chunks, splitOversizedPiece(piece, maxUnits)...)
			return
		}
		if current.Len() > 0 && currentUnits+sepUnits+pieceUnits > maxUnits {
			flush()
		}
		if current.Len() > 0 {
			current.WriteString("\n\n")
			currentUnits += sepUnits
		}
		current.WriteString(piece)
		currentUnits += pieceUnits
	}
	for _, paragraph := range paragraphs {
		appendPiece(paragraph)
	}
	flush()
	return chunks
}

// splitOversizedPiece 切分单个超预算段落：优先在本段已用容量过半时的最后一个标点断开。
func splitOversizedPiece(piece string, maxUnits int) []string {
	runes := []rune(piece)
	if maxUnits <= 0 {
		maxUnits = tokenUnitsPerToken
	}
	chunks := make([]string, 0, len(runes)/(maxUnits/tokenUnitsPerToken)+1)
	start := 0
	for start < len(runes) {
		for start < len(runes) && unicode.IsSpace(runes[start]) {
			start++
		}
		if start >= len(runes) {
			break
		}
		units := 0
		lastBreak := -1
		lastBreakUnits := 0
		end := start
		for end < len(runes) {
			u := runeTokenUnits(runes[end])
			if units+u > maxUnits {
				break
			}
			units += u
			end++
			if isSplitBreakRune(runes[end-1]) {
				lastBreak = end
				lastBreakUnits = units
			}
		}
		if end <= start {
			// 理论不会发生（单字符最多占 1 token）：保底至少前进一个字符避免死循环。
			end = start + 1
		}
		cut := end
		if lastBreak > start && lastBreakUnits*2 >= units {
			cut = lastBreak
		}
		if chunk := strings.TrimSpace(string(runes[start:cut])); chunk != "" {
			chunks = append(chunks, chunk)
		}
		start = cut
	}
	return chunks
}

// truncateAtPunctuation 在标点符号位置截断超长内容，使结果 token 估算不超过 maxTokens。
// 优先保留尽量长的标点收尾前缀；极端无标点时按可容纳字符数硬切。
func truncateAtPunctuation(text string, maxTokens int) string {
	text = strings.TrimSpace(text)
	if text == "" || maxTokens <= 0 {
		return ""
	}
	if estimateTokens(text) <= maxTokens {
		return text
	}
	maxUnits := maxTokens * tokenUnitsPerToken
	units := 0
	fitRunes := 0
	for _, r := range text {
		u := runeTokenUnits(r)
		if units+u > maxUnits {
			break
		}
		units += u
		fitRunes++
	}
	if fitRunes <= 0 {
		return ""
	}
	runes := []rune(text)
	if fitRunes > len(runes) {
		fitRunes = len(runes)
	}
	limit := fitRunes
	for limit > 0 {
		cut := textutil.TruncateAtSentence(text, limit)
		if strings.TrimSpace(cut) != "" && estimateTokens(cut) <= maxTokens {
			return cut
		}
		step := limit / 10
		if step < 1 {
			step = 1
		}
		limit -= step
	}
	return strings.TrimSpace(string(runes[:fitRunes]))
}
