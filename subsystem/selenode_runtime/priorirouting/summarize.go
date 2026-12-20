package priorirouting

// summarize.go PR08v2 重置版 abstract（长文有损摘要）能力：
// 语义符号分窗 → 逐窗嵌入 → 查询嵌入 → TopK 相关性筛选 → core + adapter.abstract
// 生成；n-gram 仅在此能力（以及 auto 的 route 模块判定）中允许触发。

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// CleanSourceText 轻度清洗原文：统一空白、去掉零宽字符、压缩行内多余空白，
// 保留换行语义供分窗使用，不改写句子内容。
func CleanSourceText(text string) string {
	replacer := strings.NewReplacer(
		"\u200b", "", "\u200c", "", "\u200d", "", "\ufeff", "",
		"\r\n", "\n", "\r", "\n", "\t", " ", "\u00a0", " ",
	)
	text = replacer.Replace(text)
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// isWindowDelimiter 判断语义分窗符号。句号、分号、问号、换行符必切；
// ASCII 英文句点仅在后面不是字母/数字时切分（避免拆开小数、域名与缩写）。
func isWindowDelimiter(runes []rune, i int) bool {
	r := runes[i]
	switch r {
	case '。', '！', '？', '；', '\n', '!', '?', ';':
		return true
	case '.':
		if i+1 >= len(runes) {
			return true
		}
		next := runes[i+1]
		return unicode.IsSpace(next) || next == '"' || next == '\'' || next == '”' || next == '’' || next == '）' || next == ')'
	}
	return false
}

// SplitTextWindows 以句号、分号、问号、换行符等语义符号把长文本切成独立的
// 文本窗口。窗口保留原句末标点，不做句中截断，也不丢弃任何非空内容。
func SplitTextWindows(text string) []string {
	cleaned := CleanSourceText(text)
	if cleaned == "" {
		return nil
	}
	runes := []rune(cleaned)
	var windows []string
	var buf []rune
	flush := func() {
		w := strings.TrimSpace(string(buf))
		buf = buf[:0]
		if w != "" {
			windows = append(windows, w)
		}
	}
	for i, r := range runes {
		buf = append(buf, r)
		if isWindowDelimiter(runes, i) {
			flush()
		}
	}
	flush()
	return windows
}

func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// AbstractResult 长文有损摘要结果。
// 有损性显式可见：Windows 为全部分窗数，Selected 为送入 LLM 的窗口数，
// Dropped = Windows - Selected；SelectedWindows 使用 1 起始的原文窗口序号。
type AbstractResult struct {
	Strategy        string    `json:"strategy"`
	Text            string    `json:"text"`
	Windows         int       `json:"windows"`
	Selected        int       `json:"selected"`
	Dropped         int       `json:"dropped"`
	SelectedWindows []int     `json:"selected_windows,omitempty"`
	SelectedScores  []float64 `json:"selected_scores,omitempty"`
	InputChars      int       `json:"input_chars"`
	SelectedChars   int       `json:"selected_chars"`
	QueryEmbedded   bool      `json:"query_embedded"`
	NgramUsed       bool      `json:"ngram_used"`
	Fallback        bool      `json:"fallback,omitempty"`
}

const abstractSystemPrompt = "你是长文有损摘要助手。输入只包含按相关性筛选出的部分原文窗口" +
	"（按原文顺序编号），其他窗口已被有意丢弃。请只依据给出的窗口回答用户需求：" +
	"保留关键事实、数字、时间与结论，剔除广告与无关内容，使用简洁中文，不要编造窗口中不存在的信息。"

func normalizeAbstractDocs(req InvokeRequest) []string {
	docs := make([]string, 0, len(req.Input.Texts)+1)
	for _, t := range req.Input.Texts {
		if strings.TrimSpace(t) != "" {
			docs = append(docs, t)
		}
	}
	if strings.TrimSpace(req.Input.Text) != "" {
		docs = append(docs, req.Input.Text)
	}
	return docs
}

func (s *Service) handleAbstract(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params AbstractParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	docs := normalizeAbstractDocs(req)
	if len(docs) == 0 {
		return nil, InvalidRequest("abstract", "abstract 缺少来源文本（input.texts / input.text）")
	}
	// 1. 语义符号分窗。
	var windows []string
	inputChars := 0
	for _, doc := range docs {
		cleaned := CleanSourceText(doc)
		inputChars += len([]rune(cleaned))
		windows = append(windows, SplitTextWindows(cleaned)...)
	}
	if len(windows) == 0 {
		return nil, InvalidRequest("abstract", "abstract 分窗后没有可用文本窗口")
	}

	// 2. 每个窗口分别生成嵌入向量，得到完整的语义向量数组。
	windowVecs := make([][]float64, len(windows))
	for i, w := range windows {
		vec, err := s.backend.EmbedText(ctx, plan.Model, w, true)
		if err != nil {
			return nil, NewProtocolError(ErrorCodeAbstractFailed, "abstract.embed_window", ErrAbstractFailed, err,
				map[string]any{"window": i + 1}, "文本窗口 %d 嵌入失败: %v", i+1, err)
		}
		if len(vec) == 0 {
			return nil, NewProtocolError(ErrorCodeAbstractFailed, "abstract.embed_window", ErrAbstractFailed,
				errors.New("返回空向量"), map[string]any{"window": i + 1}, "文本窗口 %d 嵌入为空", i+1)
		}
		windowVecs[i] = vec
	}

	// 3. 对用户查询需求生成语义向量嵌入。
	query := strings.TrimSpace(params.Query)
	if query == "" {
		query = strings.TrimSpace(req.Input.Prompt)
	}
	if query == "" {
		query = strings.TrimSpace(params.Instruction)
	}
	topK := params.TopK
	if topK <= 0 {
		topK = 5
	}
	if topK > len(windows) {
		topK = len(windows)
	}
	minSim := 0.15
	if params.MinSim != nil {
		minSim = *params.MinSim
	}

	scores := make([]float64, len(windows))
	selectedIdx := make([]int, 0, topK)
	queryEmbedded := false
	if query == "" {
		// 没有查询需求时按原文顺序选前 TopK 个窗口。
		for i := 0; i < topK; i++ {
			selectedIdx = append(selectedIdx, i)
		}
	} else {
		qvec, err := s.backend.EmbedText(ctx, plan.Model, query, true)
		if err != nil {
			return nil, NewProtocolError(ErrorCodeAbstractFailed, "abstract.embed_query", ErrAbstractFailed, err,
				nil, "查询嵌入失败: %v", err)
		}
		if len(qvec) == 0 {
			return nil, NewProtocolError(ErrorCodeAbstractFailed, "abstract.embed_query", ErrAbstractFailed,
				errors.New("返回空向量"), nil, "查询嵌入为空")
		}
		queryEmbedded = true

		// 4. 相关性比对筛选 TopK 匹配度最高的窗口（同分按原文顺序）。
		type scored struct {
			idx   int
			score float64
		}
		ranked := make([]scored, len(windows))
		for i, vec := range windowVecs {
			scores[i] = cosineSimilarity(qvec, vec)
			ranked[i] = scored{idx: i, score: scores[i]}
		}
		sort.SliceStable(ranked, func(i, j int) bool {
			if ranked[i].score == ranked[j].score {
				return ranked[i].idx < ranked[j].idx
			}
			return ranked[i].score > ranked[j].score
		})
		for _, item := range ranked {
			if len(selectedIdx) >= topK {
				break
			}
			if item.score < minSim {
				continue
			}
			selectedIdx = append(selectedIdx, item.idx)
		}
		// 阈值过滤后为空时至少保留最相关窗口，避免摘要整体落空。
		if len(selectedIdx) == 0 && len(ranked) > 0 {
			selectedIdx = append(selectedIdx, ranked[0].idx)
		}
		sort.Ints(selectedIdx)
	}

	// 5. 送入选中的 TopK 窗口，由 core + adapter.abstract 与 n-gram 先验生成摘要。
	var prompt strings.Builder
	if inst := strings.TrimSpace(params.Instruction); inst != "" {
		prompt.WriteString("用户指令：")
		prompt.WriteString(inst)
		prompt.WriteString("\n")
	}
	if query != "" {
		prompt.WriteString("用户需求：")
		prompt.WriteString(query)
		prompt.WriteString("\n")
	}
	selectedWindows := make([]int, 0, len(selectedIdx))
	selectedScores := make([]float64, 0, len(selectedIdx))
	selectedChars := 0
	for _, idx := range selectedIdx {
		fmt.Fprintf(&prompt, "\n【窗口 %d】\n%s\n", idx+1, windows[idx])
		selectedWindows = append(selectedWindows, idx+1)
		selectedScores = append(selectedScores, math.Round(scores[idx]*1e6)/1e6)
		selectedChars += len([]rune(windows[idx]))
	}
	maxTokens := req.Options.MaxTokens
	if params.MaxTokens > 0 {
		maxTokens = params.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = 512
	}
	temperature := 0.2
	if params.Temperature != nil {
		temperature = *params.Temperature
	} else if req.Options.Temperature != nil {
		temperature = *req.Options.Temperature
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    buildTextMessages(abstractSystemPrompt, prompt.String()),
		LoRA:        plan.LoRA,
		Ngram:       plan.Ngram,
		MaxTokens:   maxTokens,
		Temperature: temperature,
	})
	text := strings.TrimSpace(out.Text)
	fallback := false
	if err != nil || text == "" {
		// 生成失败时回落为选中窗口的有损拼接，保持「只输出 TopK 窗口」语义。
		parts := make([]string, 0, len(selectedIdx))
		for _, idx := range selectedIdx {
			parts = append(parts, windows[idx])
		}
		text = strings.Join(parts, "\n")
		fallback = true
	}
	res := AbstractResult{
		Strategy:        "lossy_window_topk",
		Text:            text,
		Windows:         len(windows),
		Selected:        len(selectedWindows),
		Dropped:         len(windows) - len(selectedWindows),
		SelectedWindows: selectedWindows,
		SelectedScores:  selectedScores,
		InputChars:      inputChars,
		SelectedChars:   selectedChars,
		QueryEmbedded:   queryEmbedded,
		NgramUsed:       plan.Ngram && !fallback,
		Fallback:        fallback,
	}
	return res, nil
}
