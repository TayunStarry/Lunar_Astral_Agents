package priorirouting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// 搜索管线名与宿主 SearchPlanner 的管线常量保持一致。
const (
	PipelineWeather = "weather"
	PipelineSearch  = "search"
)

// SearchRouteResult 搜索提示词路由判定结果。
type SearchRouteResult struct {
	Pipeline   string  `json:"pipeline"`
	Query      string  `json:"query"`
	City       string  `json:"city,omitempty"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source"`
}

// DigestResult 摘要结果。
type DigestResult struct {
	Strategy string `json:"strategy"`
	Text     string `json:"text"`
	Sources  int    `json:"sources"`
	Segments int    `json:"segments"`
	Selected int    `json:"selected"`
	Chars    int    `json:"chars"`
	Fallback bool   `json:"fallback,omitempty"`
}

// weatherKeywords 触发天气管线的强/弱关键词（已按小写规范化）。
var weatherStrongKeywords = []string{
	"天气", "气温", "多少度", "下雨", "降雨", "下雪", "降雪", "雷阵雨",
	"台风", "空气质量", "pm2.5", "雾霾", "紫外线", "湿度", "降水量",
	"冷不冷", "热不热", "几点日出", "几点日落", "带伞", "穿什么",
}

var weatherWeakKeywords = []string{
	"温度", "风力", "几级风", "风大", "体感", "刮风", "会不会冷", "会不会热",
}

// weatherLiveWords 表示实时/近期天气的语境词；知识类问法出现时用于区分。
var weatherLiveWords = []string{
	"今天", "明天", "后天", "现在", "当前", "今晚", "明天早上", "周末", "本周", "下周",
	"实时", "此刻", "出门", "上班", "上学", "今晚", "明早",
}

// weatherExcludeWords 命中时即使出现天气词也判为网页检索（影视/歌曲/知识/其他领域）。
var weatherExcludeWords = []string{
	"天气之子", "天气预爆", "天气预报员", "电影", "剧情", "票房", "豆瓣", "影评",
	"歌曲", "歌词", "专辑", "小说", "动漫", "动画", "漫画", "演员", "导演", "游戏",
	"攻略", "下载", "解说", "原理", "成因", "形成原因", "百科", "历史", "气候学",
}

func containsAny(text string, words []string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// ClassifySearchIntent 用确定性规则区分天气搜索与网页检索。
// 规则高置信度命中时不调用模型，保证人格自动发起检索时的速度。
func ClassifySearchIntent(instruction, cityHint string) SearchRouteResult {
	raw := strings.TrimSpace(instruction)
	lower := strings.ToLower(raw)
	out := SearchRouteResult{
		Pipeline:   PipelineSearch,
		Query:      raw,
		City:       strings.TrimSpace(cityHint),
		Confidence: 0.75,
		Source:     "rule",
	}
	if raw == "" {
		out.Confidence = 0
		return out
	}

	weatherHit := containsAny(lower, weatherStrongKeywords) || containsAny(lower, weatherWeakKeywords)
	if !weatherHit {
		return out
	}

	// 知识问答/影视作品等场景里的「天气」不是天气查询；但明确带近期时间语境时仍按天气。
	live := containsAny(lower, weatherLiveWords)
	if containsAny(lower, weatherExcludeWords) && !live {
		out.Confidence = 0.85
		return out
	}
	// 「为什么下雨」「雨是怎么形成的」这类知识问题且没有近期语境，走网页检索。
	if !live && containsAny(lower, []string{"为什么", "怎么形成", "如何形成", "什么原理", "是什么意思"}) {
		out.Confidence = 0.8
		return out
	}

	// 明确带有数值换算语义（如「100华氏度是多少摄氏度」）不是天气预报。
	if strings.Contains(lower, "等于多少") || strings.Contains(lower, "换算") ||
		strings.Contains(lower, "摄氏度") && strings.Contains(lower, "华氏度") {
		return out
	}

	out.Pipeline = PipelineWeather
	if containsAny(lower, weatherStrongKeywords) {
		out.Confidence = 0.92
	} else {
		// 弱关键词（如「风大」「温度」）单独出现时置信度不足以跳过模型复核。
		out.Confidence = 0.65
	}
	if out.City == "" {
		out.City = extractCityFromInstruction(raw)
	}
	// 天气管线只需要城市/地点，不需要把整句口语原样当检索词。
	if out.City != "" {
		out.Query = out.City
	}
	return out
}

// extractCityFromInstruction 从口语化天气问句里剥离天气词、时间词与疑问词，
// 得到一个简短的地名候选；无法确定时返回空串（由天气管线自行定位）。
func extractCityFromInstruction(instruction string) string {
	replacer := strings.NewReplacer(
		"，", " ", "。", " ", "？", " ", "?", " ", "！", " ", "!", " ", ",", " ",
		"天气", " ", "气温", " ", "温度", " ", "多少度", " ", "怎么样", " ", "如何", " ",
		"今天", " ", "明天", " ", "后天", " ", "现在", " ", "当前", " ", "今晚", " ",
		"周末", " ", "本周", " ", "下周", " ", "实时", " ", "预报", " ", "查询", " ",
		"查一下", " ", "看一下", " ", "看看", " ", "帮我", " ", "请问", " ", "一下", " ",
		"外面", " ", "这里", " ", "那里", " ", "会不会", " ", "冷不冷", " ",
		"热不热", " ", "下雨", " ", "下雪", " ", "带伞", " ", "穿什么", " ", "空气质量", " ",
		"风大", " ", "几级风", " ", "体感", " ", "刮风", " ", "风力", " ",
		"多少", " ", "吗", " ", "呢", " ",
	)
	cleaned := replacer.Replace(instruction)
	fields := strings.Fields(cleaned)
	best := ""
	rejectSubs := []string{"吗", "呢", "吧", "啊", "几", "什么", "怎么", "多少", "冷", "热", "风", "雨", "雪", "温", "度", "伞", "穿"}
	for _, field := range fields {
		runes := []rune(strings.TrimSpace(field))
		if len(runes) < 2 || len(runes) > 8 {
			continue
		}
		ok := true
		for _, r := range runes {
			if !unicode.Is(unicode.Han, r) && r != '·' {
				ok = false
				break
			}
		}
		if ok && containsAny(field, rejectSubs) {
			ok = false
		}
		if ok && len(runes) > len([]rune(best)) {
			best = string(runes)
		}
	}
	return best
}

func (s *Service) handleSearchRoute(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params SearchRouteParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	instruction := strings.TrimSpace(params.Instruction)
	if instruction == "" {
		instruction = strings.TrimSpace(req.Input.Text)
	}
	if instruction == "" {
		return nil, fmt.Errorf("%w: search_route 缺少指令文本", ErrInvalidRequest)
	}
	result := ClassifySearchIntent(instruction, params.City)
	// 规则低置信度且调用方允许时，才启用 router LoRA 做模型复核。
	if params.UseModel && result.Confidence < 0.7 {
		if modelResult, err := s.modelSearchRoute(ctx, plan, instruction, params.City); err == nil {
			modelResult.Source = "model"
			return modelResult, nil
		}
	}
	return result, nil
}

func (s *Service) modelSearchRoute(ctx context.Context, plan RoutePlan, instruction, cityHint string) (SearchRouteResult, error) {
	system := "你是搜索提示词路由器。判断请求应走 weather（实时天气查询）还是 search（网页检索）。" +
		`只输出一个 JSON 对象：{"pipeline":"weather|search","query":"检索词","city":"城市或空","confidence":0.0}。`
	user := instruction
	if strings.TrimSpace(cityHint) != "" {
		user += "\n已知城市：" + cityHint
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    buildTextMessages(system, user),
		LoRA:        plan.LoRA,
		Engram:      plan.Engram,
		MaxTokens:   96,
		Temperature: 0,
	})
	if err != nil {
		return SearchRouteResult{}, err
	}
	jsonPart := extractJSONObject(out.Text)
	var parsed struct {
		Pipeline   string  `json:"pipeline"`
		Query      string  `json:"query"`
		City       string  `json:"city"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(jsonPart), &parsed); err != nil {
		return SearchRouteResult{}, fmt.Errorf("路由模型输出不是合法 JSON: %w", err)
	}
	pipeline := strings.ToLower(strings.TrimSpace(parsed.Pipeline))
	if pipeline != PipelineWeather && pipeline != PipelineSearch {
		return SearchRouteResult{}, fmt.Errorf("路由模型返回未知管线: %q", parsed.Pipeline)
	}
	query := strings.TrimSpace(parsed.Query)
	if query == "" {
		query = instruction
	}
	conf := parsed.Confidence
	if conf <= 0 || conf > 1 {
		conf = 0.7
	}
	return SearchRouteResult{
		Pipeline:   pipeline,
		Query:      query,
		City:       strings.TrimSpace(parsed.City),
		Confidence: conf,
	}, nil
}

func extractJSONObject(text string) string {
	l := strings.Index(text, "{")
	r := strings.LastIndex(text, "}")
	if l >= 0 && r > l {
		return text[l : r+1]
	}
	return text
}

// ---------------------------------------------------------------------------
// 搜索摘要：提取式（嵌入向量选句）与生成式（LLM 摘要）
// ---------------------------------------------------------------------------

// ExtractiveOptions 提取式摘要参数。
type ExtractiveOptions struct {
	TopK     int
	MaxChars int
	MinSim   float64
}

func (o ExtractiveOptions) normalized() ExtractiveOptions {
	if o.TopK <= 0 {
		o.TopK = 8
	}
	if o.MaxChars <= 0 {
		o.MaxChars = 800
	}
	if o.MinSim < 0 {
		o.MinSim = 0
	}
	return o
}

// CleanSearchText 轻度清洗网页正文：统一空白、去掉零宽字符，不改变句子内容。
func CleanSearchText(text string) string {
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

// SplitSegments 按中英文标点把清洗后的文本切成句子级片段；过长的句子再按逗号切分，
// 保证每个片段都是完整可读的语义单元，不做句中截断。
func SplitSegments(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = 160
	}
	cleaned := CleanSearchText(text)
	if cleaned == "" {
		return nil
	}
	var segments []string
	var buf []rune
	flush := func() {
		seg := strings.TrimSpace(string(buf))
		buf = buf[:0]
		if seg == "" {
			return
		}
		if len([]rune(seg)) <= maxRunes {
			segments = append(segments, seg)
			return
		}
		// 长句按逗号/分号二次切分；仍超长则整段保留（不截断信息）。
		parts := splitByRunes(seg, []rune("，,；;、"))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				segments = append(segments, p)
			}
		}
	}
	for _, r := range cleaned {
		switch r {
		case '。', '！', '？', '!', '?', '；', ';', '\n':
			buf = append(buf, r)
			flush()
		default:
			buf = append(buf, r)
		}
	}
	flush()
	return segments
}

func splitByRunes(s string, seps []rune) []string {
	isSep := func(r rune) bool {
		for _, sep := range seps {
			if r == sep {
				return true
			}
		}
		return false
	}
	var out []string
	var buf []rune
	for _, r := range s {
		if isSep(r) {
			if len(buf) > 0 {
				out = append(out, string(buf))
				buf = buf[:0]
			}
			continue
		}
		buf = append(buf, r)
	}
	if len(buf) > 0 {
		out = append(out, string(buf))
	}
	return out
}

func meaningfulSegment(seg string) bool {
	runes := []rune(strings.TrimSpace(seg))
	if len(runes) < 4 {
		return false
	}
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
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

// TextEmbedFunc 单条文本嵌入函数。
type TextEmbedFunc func(ctx context.Context, text string) ([]float64, error)

// ExtractiveDigest 基于嵌入向量的提取式摘要：按标点切句 → 向量相关性打分 →
// 取高相关片段并按原文顺序拼回。不调用生成模型，适合人格发起搜索的速度优先路径。
func ExtractiveDigest(ctx context.Context, embed TextEmbedFunc, query string, docs []string, opts ExtractiveOptions) (DigestResult, error) {
	opts = opts.normalized()
	var candidates []string
	seen := map[string]bool{}
	for _, doc := range docs {
		for _, seg := range SplitSegments(doc, 160) {
			if !meaningfulSegment(seg) {
				continue
			}
			key := strings.TrimSpace(seg)
			if seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, key)
		}
	}
	res := DigestResult{Strategy: DigestExtractive, Sources: len(docs), Segments: len(candidates)}
	if len(candidates) == 0 {
		return res, errors.New("清洗后没有可摘要的正文片段")
	}
	if embed == nil {
		return res, errors.New("缺少嵌入函数")
	}

	query = strings.TrimSpace(query)
	selectedIdx := make([]int, 0, opts.TopK)
	scores := make([]float64, len(candidates))

	if query == "" {
		// 没有查询主题时按原文顺序取片段，直到字符预算用尽。
		for i := range candidates {
			selectedIdx = append(selectedIdx, i)
		}
	} else {
		qvec, err := embed(ctx, query)
		if err != nil {
			return res, fmt.Errorf("查询嵌入失败: %w", err)
		}
		type scored struct {
			idx   int
			score float64
		}
		ranked := make([]scored, 0, len(candidates))
		embedOK := 0
		for i, cand := range candidates {
			vec, err := embed(ctx, cand)
			if err != nil {
				continue // 单句嵌入失败不拖垮整次摘要
			}
			embedOK++
			scores[i] = cosineSimilarity(qvec, vec)
			ranked = append(ranked, scored{idx: i, score: scores[i]})
		}
		if embedOK == 0 {
			return res, errors.New("所有候选片段嵌入均失败")
		}
		sort.SliceStable(ranked, func(i, j int) bool {
			if ranked[i].score == ranked[j].score {
				return ranked[i].idx < ranked[j].idx
			}
			return ranked[i].score > ranked[j].score
		})
		picked := 0
		for _, item := range ranked {
			if picked >= opts.TopK {
				break
			}
			if item.score < opts.MinSim {
				continue
			}
			selectedIdx = append(selectedIdx, item.idx)
			picked++
		}
		// 阈值过滤后为空时至少保留最相关的片段，避免摘要整体落空。
		if len(selectedIdx) == 0 && len(ranked) > 0 {
			selectedIdx = append(selectedIdx, ranked[0].idx)
		}
		sort.Ints(selectedIdx)
	}

	var parts []string
	total := 0
	for _, idx := range selectedIdx {
		seg := candidates[idx]
		n := len([]rune(seg))
		if len(parts) > 0 && total+n+1 > opts.MaxChars {
			break
		}
		if len(parts) == 0 && n > opts.MaxChars {
			// 首句超预算仍整句保留，避免句中截断。
			parts = append(parts, seg)
			total = n
			break
		}
		parts = append(parts, seg)
		total += n + 1
	}
	res.Text = strings.Join(parts, "\n")
	res.Selected = len(parts)
	res.Chars = len([]rune(res.Text))
	if res.Text == "" {
		return res, errors.New("摘要结果为空")
	}
	return res, nil
}

// AbstractiveDigest 调用工具模型 LLM 部分生成搜索摘要。
func (s *Service) AbstractiveDigest(ctx context.Context, plan RoutePlan, req InvokeRequest, params SearchDigestParams, docs []string) (DigestResult, error) {
	system := "你是搜索摘要助手。只根据给定来源正文回答用户问题，剔除广告和无关内容；" +
		"保留关键事实、数字与时间，使用简洁中文，不编造来源中不存在的信息。"
	var b strings.Builder
	if strings.TrimSpace(params.Instruction) != "" {
		b.WriteString("用户指令：")
		b.WriteString(params.Instruction)
		b.WriteString("\n")
	}
	if strings.TrimSpace(params.Query) != "" {
		b.WriteString("检索词：")
		b.WriteString(params.Query)
		b.WriteString("\n")
	}
	for i, doc := range docs {
		cleaned := CleanSearchText(doc)
		if cleaned == "" {
			continue
		}
		fmt.Fprintf(&b, "\n【来源 %d】\n%s\n", i+1, cleaned)
	}
	maxTokens := params.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 512
	}
	temp := 0.2
	if params.Temperature != nil {
		temp = *params.Temperature
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    buildTextMessages(system, b.String()),
		LoRA:        plan.LoRA,
		Engram:      plan.Engram,
		MaxTokens:   maxTokens,
		Temperature: temp,
	})
	if err != nil {
		return DigestResult{}, err
	}
	text := strings.TrimSpace(out.Text)
	if text == "" {
		return DigestResult{}, errors.New("生成式摘要返回空文本")
	}
	return DigestResult{
		Strategy: DigestAbstractive,
		Text:     text,
		Sources:  len(docs),
		Chars:    len([]rune(text)),
	}, nil
}

func (s *Service) extractiveForPlan(ctx context.Context, plan RoutePlan, params SearchDigestParams, docs []string) (DigestResult, error) {
	embed := func(c context.Context, text string) ([]float64, error) {
		return s.backend.EmbedText(c, plan.Model, text, true)
	}
	minSim := 0.15
	if params.MinSim != nil {
		minSim = *params.MinSim
	}
	return ExtractiveDigest(ctx, embed, params.Query, docs, ExtractiveOptions{
		TopK:     params.TopK,
		MaxChars: params.MaxChars,
		MinSim:   minSim,
	})
}

func (s *Service) handleSearchDigest(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params SearchDigestParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	docs := make([]string, 0, len(req.Input.Texts)+1)
	for _, t := range req.Input.Texts {
		if strings.TrimSpace(t) != "" {
			docs = append(docs, t)
		}
	}
	if len(docs) == 0 && strings.TrimSpace(req.Input.Text) != "" {
		docs = append(docs, req.Input.Text)
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("%w: search_digest 缺少来源正文", ErrInvalidRequest)
	}
	if params.Query == "" {
		params.Query = req.Input.Prompt
	}
	if params.Query == "" && params.Instruction != "" {
		params.Query = params.Instruction
	}
	strategy, err := ResolveDigestStrategy(params.Strategy, params.Origin)
	if err != nil {
		return nil, err
	}
	if strategy == DigestExtractive {
		return s.extractiveForPlan(ctx, plan, params, docs)
	}
	res, err := s.AbstractiveDigest(ctx, plan, req, params, docs)
	if err != nil {
		// 生成式失败时回落到提取式（同一模型句柄的嵌入能力），保证摘要可用。
		fallbackPlan := plan
		fallbackPlan.LoRA = ""
		res, ferr := s.extractiveForPlan(ctx, fallbackPlan, params, docs)
		if ferr != nil {
			return nil, fmt.Errorf("生成式摘要失败(%v)，提取式回落也失败: %w", err, ferr)
		}
		res.Fallback = true
		return res, nil
	}
	return res, nil
}
