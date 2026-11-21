package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

// SelfWriter 用最近日记更新"会变的那部分自己"，核心人设永远来自配置。
type SelfWriter struct {
	llm  llm.LLMProvider
	nick string
}

func NewSelfWriter(provider llm.LLMProvider) *SelfWriter {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	if nick == "" {
		nick = "语瞳"
	}
	return &SelfWriter{llm: provider, nick: nick}
}

// Update 从最近日记归纳自我卡；没有依据的条目会被丢弃，不会凭空编造。
func (s *SelfWriter) Update(ctx context.Context, diaries []Diary, prev SelfCard) (*SelfCard, int, error) {
	if s.llm == nil {
		return nil, 0, fmt.Errorf("没有配置思考模型")
	}

	persona := strings.TrimSpace(config.AppConfig.Personality.BaseIdentity)
	if persona == "" {
		persona = fmt.Sprintf("你是%s，一个有自己的生活、自己想法的人。", s.nick)
	}

	system := fmt.Sprintf(`%s

你现在依据最近两周的日记，更新"会变的那部分自己"。核心人设不会改。

规则：
- 只能归纳日记里确实出现过的事，不能新增事件、不能编造；
- tastes（最近喜欢/不喜欢什么）最多 5 条，每条不超过 20 字；
- doing（正在追/在做的事）最多 3 条，每条不超过 20 字；
- caring（最近在意的人或事）最多 3 条，每条不超过 20 字；
- narrative 用第一人称写 200 字以内，只能复述日记里出现过的事，不要编造；
- 某一栏没有依据就留空数组或空字符串；
- 不要提到"系统""任务""工具""模型""prompt"这些词。

只输出 JSON：{"tastes":["..."],"doing":["..."],"caring":["..."],"narrative":"..."}，不要代码块、不要解释。`, persona)

	var blocks []string
	for _, d := range diaries {
		body := cleanText(d.Content, 300)
		if body == "" {
			continue
		}
		blocks = append(blocks, fmt.Sprintf("[%s] %s", d.Day, body))
		if len(blocks) >= 10 {
			break
		}
	}
	user := "最近两周的日记：\n" + strings.Join(blocks, "\n")

	resp, err := s.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
	if err != nil {
		return nil, 0, err
	}
	tokens := 0
	content := ""
	if resp != nil {
		tokens = resp.PromptTokens + resp.CompletionTokens
		content = resp.Content
	}

	next, ok := parseSelfJSON(content)
	if !ok {
		return nil, tokens, fmt.Errorf("自我卡 JSON 解析失败")
	}

	corpus := strings.Join(blocks, "\n")
	next.Tastes = filterSupported(next.Tastes, corpus, 5, prev.Tastes)
	next.Doing = filterSupported(next.Doing, corpus, 3, prev.Doing)
	next.Caring = filterSupported(next.Caring, corpus, 3, prev.Caring)
	if !narrativeSupported(next.Narrative, corpus) {
		next.Narrative = prev.Narrative
	}
	return next, tokens, nil
}

func parseSelfJSON(raw string) (*SelfCard, bool) {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	var sc SelfCard
	if err := json.Unmarshal([]byte(raw[start:end+1]), &sc); err != nil {
		return nil, false
	}
	sc.Narrative = cleanText(sc.Narrative, 260)
	if len(sc.Tastes)+len(sc.Doing)+len(sc.Caring) == 0 && sc.Narrative == "" {
		return nil, false
	}
	return &sc, true
}

// filterSupported 只保留能在日记原文里找到依据的条目；新条目全被丢弃时沿用旧值。
func filterSupported(items []string, corpus string, max int, prev []string) []string {
	out := make([]string, 0, max)
	for _, it := range items {
		c := cleanText(it, 20)
		if c == "" || !supportedBy(c, corpus) {
			continue
		}
		out = append(out, c)
		if len(out) >= max {
			break
		}
	}
	if len(out) == 0 {
		return prev
	}
	return out
}

// supportedBy 用相邻两字判断这句话是否有日记原文依据（中文不需要分词）。
func supportedBy(item, corpus string) bool {
	r := []rune(item)
	if len(r) < 2 {
		return false
	}
	for i := 0; i+1 < len(r); i++ {
		if strings.Contains(corpus, string(r[i:i+2])) {
			return true
		}
	}
	return false
}

func narrativeSupported(narrative, corpus string) bool {
	if narrative == "" {
		return true
	}
	r := []rune(narrative)
	total, hit := 0, 0
	for i := 0; i+1 < len(r); i++ {
		total++
		if strings.Contains(corpus, string(r[i:i+2])) {
			hit++
		}
	}
	if total == 0 {
		return false
	}
	return float64(hit)/float64(total) >= 0.5
}
