package Search

// query.go 确定性查询规划：天气直连识别、检索词整理。
//
// 规划阶段不调用任何模型：搜索执行流程只保留摘要阶段对 default_reasoning 的调度，
// 既缩短启动延迟，也避免规划模型产生不确定的路由结果。

import (
	"strings"
	"unicode"
)

const (
	// PipelineSearch 浏览器联网检索管线。
	PipelineSearch = "search"
	// PipelineWeather 天气直连管线（内置天气数据源，跳过检索与摘要）。
	PipelineWeather = "weather"
)

// Decision 一次查询的确定性规划结果。
type Decision struct {
	Pipeline string
	Query    string
	City     string
}

// weatherStrongKeywords 触发天气管线的强关键词（小写）。
var weatherStrongKeywords = []string{
	"天气", "气温", "多少度", "下雨", "降雨", "下雪", "降雪", "雷阵雨",
	"台风", "空气质量", "pm2.5", "雾霾", "紫外线", "湿度", "降水量",
	"冷不冷", "热不热", "几点日出", "几点日落", "带伞", "穿什么",
}

// weatherWeakKeywords 弱关键词：需要与近期/实时语境词同时出现才判为天气查询。
var weatherWeakKeywords = []string{
	"温度", "风力", "几级风", "风大", "体感", "刮风", "会不会冷", "会不会热",
}

// weatherLiveWords 实时/近期天气语境词。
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

// searchPrefixes 口语化检索指令前缀（按长度从长到短排序，循环剥离）。
// 单字/裸动词只带空白边界时剥离，避免误伤「搜索算法」这类本身就是检索词的开头。
var searchPrefixes = []string{
	"请帮我联网搜索一下", "帮我联网搜索一下", "联网搜索一下", "请帮我搜索一下", "帮我搜索一下",
	"请帮我搜一下", "帮我搜一下", "请帮我查一下", "帮我查一下", "帮我查一查", "帮我查查",
	"帮我搜一搜", "帮我搜搜", "帮我看看", "请帮我搜", "请帮我查", "请帮我找",
	"搜索一下", "搜一下", "搜一搜", "查一下", "查一查", "找一找", "网上搜索", "网上搜一下",
	"网搜", "查查", "看看", "请问",
	"搜索 ", "搜 ", "查 ",
}

// searchSuffixes 口语化检索指令尾缀。
var searchSuffixes = []string{"，谢谢", "。谢谢", "谢谢", "麻烦了", "可以吗", "行吗"}

// planInstruction 依据确定性规则生成管线决策。
func planInstruction(instruction string) Decision {
	raw := strings.TrimSpace(instruction)
	if raw == "" {
		return Decision{Pipeline: PipelineSearch}
	}
	if isWeatherQuery(strings.ToLower(raw)) {
		city := extractCityFromInstruction(raw)
		query := raw
		if city != "" {
			query = city
		}
		return Decision{Pipeline: PipelineWeather, Query: query, City: city}
	}
	query := normalizeSearchQuery(raw)
	if query == "" {
		query = raw
	}
	return Decision{Pipeline: PipelineSearch, Query: query}
}

// isWeatherQuery 判断是否为实时/近期天气查询。
func isWeatherQuery(lower string) bool {
	if lower == "" {
		return false
	}
	strong := containsAny(lower, weatherStrongKeywords)
	weak := containsAny(lower, weatherWeakKeywords)
	if !strong && !weak {
		return false
	}
	live := containsAny(lower, weatherLiveWords)
	if containsAny(lower, weatherExcludeWords) && !live {
		return false
	}
	if !live && containsAny(lower, []string{"为什么", "怎么形成", "如何形成", "什么原理", "是什么意思"}) {
		return false
	}
	if strings.Contains(lower, "等于多少") || strings.Contains(lower, "换算") ||
		(strings.Contains(lower, "摄氏度") && strings.Contains(lower, "华氏度")) {
		return false
	}
	return strong || (weak && live)
}

// normalizeSearchQuery 去掉口语化前后缀，保留核心检索词。
// 清洗结果为空时返回空串，由调用方回退原始指令。
func normalizeSearchQuery(instruction string) string {
	query := strings.TrimSpace(instruction)
	query = strings.Trim(query, "“”\"'「」『』")
	for {
		stripped := false
		for _, prefix := range searchPrefixes {
			if !strings.HasPrefix(query, prefix) {
				continue
			}
			rest := strings.TrimSpace(strings.TrimPrefix(query, prefix))
			if rest == "" {
				continue
			}
			query = rest
			stripped = true
			break
		}
		if !stripped {
			break
		}
	}
	for _, suffix := range searchSuffixes {
		if !strings.HasSuffix(query, suffix) {
			continue
		}
		if rest := strings.TrimSpace(strings.TrimSuffix(query, suffix)); rest != "" {
			query = rest
		}
	}
	query = strings.TrimSpace(query)
	query = strings.Trim(query, "“”\"'「」『』")
	return query
}

func containsAny(text string, words []string) bool {
	for _, word := range words {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// extractCityFromInstruction 从口语化天气问句里剥离天气词、时间词与疑问词，
// 得到一个简短的地名候选；无法确定时返回空串（由天气数据源按请求方 IP 定位）。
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
