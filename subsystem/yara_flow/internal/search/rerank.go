package websearch

import (
	"sort"
	"strings"
)

// ── 语义相关门 ──
// 召回后按查询相关性过滤：有 embedding 用语义阈值（低于阈值丢弃，不做重排）；
// 无 embedding 退回关键词兜底门。正文级判定用 chunk + max-pooling，避免长文向量稀释。
// 语义分只当"是否相关"的门槛，不覆盖 RRF 融合/引擎名次顺序——短文本(标题+摘要)的
// 余弦分不可靠（如 0.52~0.56 边缘徘徊），用它重排会挤掉真正靠前的结果。

// Reranker 相关门排序器
type Reranker struct {
	embedding       EmbeddingProvider
	minScore        float64 // 标题+摘要级相关门阈值
	contentMinScore float64 // 正文级相关门阈值（max-pooling 分偏低，独立更低一档）
	debugLog        func(string, ...any)
}

// NewReranker 创建相关门（默认阈值 defaultMinScore）
func NewReranker(e EmbeddingProvider, dl func(string, ...any)) *Reranker {
	if e == nil {
		return nil
	}
	return &Reranker{embedding: e, minScore: defaultMinScore, contentMinScore: defaultContentMinScore, debugLog: dl}
}

// SetMinScore 覆盖阈值（0=保留默认）
func (r *Reranker) SetMinScore(v float64) {
	if v > 0 {
		r.minScore = v
	}
}

// MinScore 当前阈值
func (r *Reranker) MinScore() float64 {
	if r == nil || r.minScore <= 0 {
		return defaultMinScore
	}
	return r.minScore
}

// Gate 对（标题+摘要）做相关门：低于阈值直接丢弃，保留原顺序（RRF 融合名次）不做余弦重排。
func (r *Reranker) Gate(items []ProviderItem, query string) []ProviderItem {
	if len(items) == 0 || query == "" {
		return items
	}
	// 无 embedding：保留覆盖度排序后的结果
	if r == nil || r.embedding == nil {
		return items
	}

	qv, err := r.embedding.GetEmbedding(query)
	if err != nil {
		if r.debugLog != nil {
			r.debugLog("[相关门] 查询向量失败 %v，退回关键词门", err)
		}
		return keywordGate(items, query)
	}

	var out []ProviderItem
	for _, it := range items {
		text := it.Title + " " + it.Snippet
		if text == "" {
			continue
		}
		iv, ierr := r.embedding.GetEmbedding(text)
		if ierr != nil {
			continue
		}
		sim := cosineSimilarity(qv, iv)
		if sim >= r.MinScore() {
			it.Score = sim
			out = append(out, it)
		}
	}
	// 保留 items 原始顺序（RRF/引擎名次）而非按 cosine 重排，见包注释。
	return out
}

// ContentRelevant 判定抓取的正文是否与查询相关。
// 混合检索策略（Hybrid Search）：
//
//	短"实体型"查询（≤2 个有效词，如专有名词/生僻术语）→ 向量对精确实体天然弱，
//	优先用关键词精确命中判定相关，避免 embedding 低分误杀；
//	长自然语言查询 → 短查询 vs 长正文直接比相似度会把信号摊薄，切段逐段比取最高分（max-pooling）。
func (r *Reranker) ContentRelevant(query, content string) bool {
	if query == "" || content == "" {
		return false
	}
	// 短实体型查询：向量弱、关键词强，正文开头含全部查询词即判定相关
	if len(queryTokens(query)) <= 2 && keywordMatch(query, truncateText(content, 1200)) {
		return true
	}
	if r == nil || r.embedding == nil {
		return keywordMatch(query, truncateText(content, 1200))
	}
	qv, err := r.embedding.GetEmbedding(query)
	if err != nil {
		return keywordMatch(query, truncateText(content, 1200))
	}
	best := 0.0
	for _, chunk := range chunkText(content, 400) {
		cv, cerr := r.embedding.GetEmbedding(chunk)
		if cerr != nil {
			continue
		}
		if sim := cosineSimilarity(qv, cv); sim > best {
			best = sim
		}
	}
	if best >= r.contentScore() {
		if r.debugLog != nil {
			r.debugLog("[相关门] 正文 max-pooling 相关度 %.3f ≥ %.3f", best, r.contentScore())
		}
		return true
	}
	return false
}

// contentScore 正文级相关门阈值（独立于标题门，默认 defaultContentMinScore）
func (r *Reranker) contentScore() float64 {
	if r == nil || r.contentMinScore <= 0 {
		return defaultContentMinScore
	}
	return r.contentMinScore
}

// chunkText 按 rune 切段，含少量重叠避免切断关键信息
func chunkText(text string, size int) []string {
	rs := []rune(text)
	if len(rs) <= size {
		return []string{text}
	}
	var out []string
	step := size / 2
	for i := 0; i < len(rs); i += step {
		end := i + size
		if end > len(rs) {
			end = len(rs)
		}
		out = append(out, string(rs[i:end]))
		if end == len(rs) {
			break
		}
	}
	return out
}

// RankByCoverage 按查询词覆盖度排序：标题命中权重 2、摘要权重 1，标题命中全部词再加分。
// 保留覆盖度达到最高覆盖 75% 的条目；没有全词命中时返回 false，表示结果可能被引擎降级。
func RankByCoverage(items []ProviderItem, query string) ([]ProviderItem, bool) {
	tokens := queryTokens(query)
	if len(tokens) == 0 || len(items) == 0 {
		return items, true
	}
	type row struct {
		item  ProviderItem
		score int
		cover int
		idx   int
	}
	rows := make([]row, 0, len(items))
	maxCover := 0
	for i, it := range items {
		cover := tokenHits(tokens, it.Title+" "+it.Snippet)
		titleHits := tokenHits(tokens, it.Title)
		score := titleHits*2 + tokenHits(tokens, it.Snippet)
		if titleHits == len(tokens) {
			score += len(tokens)
		}
		if cover > maxCover {
			maxCover = cover
		}
		rows = append(rows, row{item: it, score: score, cover: cover, idx: i})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].score != rows[j].score {
			return rows[i].score > rows[j].score
		}
		return rows[i].idx < rows[j].idx
	})

	need := (maxCover*3 + 3) / 4
	if need < 1 {
		need = 1
	}
	out := make([]ProviderItem, 0, len(rows))
	for _, r := range rows {
		if r.cover >= need {
			out = append(out, r.item)
		}
	}
	// 全词命中，或长查询里只差一个词，都算找到了真正匹配。
	full := maxCover == len(tokens) || (len(tokens) >= 4 && maxCover >= len(tokens)-1)
	return out, full
}

// tokenHits 返回文本命中的 token 数。
func tokenHits(tokens []string, text string) int {
	low := strings.ToLower(text)
	n := 0
	for _, t := range tokens {
		if strings.Contains(low, t) {
			n++
		}
	}
	return n
}

// keywordGate 关键词门：查询的有效 token 覆盖数达到要求才算相关。
func keywordGate(items []ProviderItem, query string) []ProviderItem {
	tokens := queryTokens(query)
	if len(tokens) == 0 {
		return items
	}
	need := keywordNeed(len(tokens))
	var out []ProviderItem
	for _, it := range items {
		if tokensCover(tokens, it.Title+" "+it.Snippet) >= need {
			out = append(out, it)
		}
	}
	return out
}

// keywordMatch 关键词命中（用于正文级兜底），覆盖率要求与标题门一致。
func keywordMatch(query, text string) bool {
	tokens := queryTokens(query)
	if len(tokens) == 0 {
		return text != ""
	}
	return tokensCover(tokens, text) >= keywordNeed(len(tokens))
}

// keywordNeed 需要命中的 token 数：两个词要求全中，三个词要求两个，更多要求过半。
func keywordNeed(n int) int {
	if n <= 2 {
		return n
	}
	if n == 3 {
		return 2
	}
	return (n + 1) / 2
}

// queryTokens 提取查询关键词；中文连续串拆成二字词，避免整句被当成一个词。
func queryTokens(query string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || stopWord[w] || seen[w] {
			return
		}
		seen[w] = true
		out = append(out, w)
	}
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		word := string(cur)
		cur = nil
		if isCJKRune([]rune(word)[0]) {
			runes := []rune(word)
			if len(runes) == 1 {
				add(word)
				return
			}
			for i := 0; i+1 < len(runes); i++ {
				add(string(runes[i : i+2]))
			}
			return
		}
		if len([]rune(word)) >= 2 {
			add(word)
		}
	}
	for _, r := range strings.ToLower(query) {
		if isTokenRune(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func isCJKRune(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff
}

func isTokenRune(r rune) bool {
	if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
		return true
	}
	if r >= 0x4e00 && r <= 0x9fff { // CJK
		return true
	}
	return false
}

// tokensCover 返回命中的 token 数。
func tokensCover(tokens []string, text string) int {
	low := strings.ToLower(text)
	n := 0
	for _, t := range tokens {
		if strings.Contains(low, t) {
			n++
		}
	}
	return n
}

var stopWord = map[string]bool{
	"如何": true, "什么": true, "怎么": true, "为什么": true, "哪个": true,
	"the": true, "and": true, "for": true, "with": true, "this": true,
	"that": true, "from": true, "are": true, "you": true, "how": true,
	"what": true, "why": true, "which": true, "when": true, "where": true,
}
