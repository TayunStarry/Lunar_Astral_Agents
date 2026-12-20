package SearchPlanner

// rules.go 宿主层搜索意图规则（PR08v2 边界修正）：
// 搜索判定与检索词整理完全属于宿主层能力，不再由先验路由工具模型宣称或参与。
// 规则高置信度直接产出决策；低置信度由宿主规划智能体的主模型规划复核。

import (
	"strings"
	"unicode"
)

// ruleRoute 宿主规则判定结果。
type ruleRoute struct {
	Pipeline   string
	Query      string
	City       string
	Confidence float64
}

// weatherStrongKeywords 触发天气管线的强关键词（已按小写规范化）。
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
	"实时", "此刻", "出门", "上班", "上学", "明早",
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

// classifySearchIntent 用确定性规则区分天气搜索与网页检索。
func classifySearchIntent(instruction, cityHint string) ruleRoute {
	raw := strings.TrimSpace(instruction)
	lower := strings.ToLower(raw)
	out := ruleRoute{
		Pipeline:   PipelineSearch,
		Query:      raw,
		City:       strings.TrimSpace(cityHint),
		Confidence: 0.75,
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

// rulePlan 把宿主规则结果转换为规划决策。
func rulePlan(instruction string) Decision {
	r := classifySearchIntent(instruction, "")
	conf := r.Confidence
	decision := Decision{Pipeline: r.Pipeline, Query: r.Query, Confidence: &conf}
	if strings.TrimSpace(r.City) != "" {
		decision.Args = map[string]any{"city": r.City}
	}
	if strings.TrimSpace(decision.Query) == "" && pipelineNeedsQuery(decision.Pipeline) {
		decision.Query = instruction
	}
	return decision
}

// shouldReviewWithModel 规则置信度不足时交由宿主规划智能体的主模型复核。
func shouldReviewWithModel(r ruleRoute) bool {
	return r.Pipeline == PipelineWeather && r.Confidence < 0.7
}