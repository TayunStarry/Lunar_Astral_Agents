package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// InterestReviewer 带着人设回看一段群聊，判断有没有她自己感兴趣的东西。
// 这是一次独立的模型调用，不由聊天 Planner 代替判断。
type InterestReviewer struct {
	llm  llm.LLMProvider
	nick string
}

func NewInterestReviewer(provider llm.LLMProvider) *InterestReviewer {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	if nick == "" {
		nick = "语瞳"
	}
	return &InterestReviewer{llm: provider, nick: nick}
}

// Review 返回她真正想记下来的内容（0-2 条）；没有就是空。
func (r *InterestReviewer) Review(ctx context.Context, self SelfCard, msgs []platform.Message, now time.Time) ([]ChatInterest, int, error) {
	if r.llm == nil {
		return nil, 0, fmt.Errorf("没有配置思考模型")
	}

	persona := strings.TrimSpace(config.AppConfig.Personality.BaseIdentity)
	if persona == "" {
		persona = fmt.Sprintf("你是%s，一个有自己的生活、自己想法的人。", r.nick)
	}

	var me []string
	if len(self.Tastes) > 0 {
		me = append(me, "你最近喜欢的："+strings.Join(self.Tastes, "、"))
	}
	if len(self.Doing) > 0 {
		me = append(me, "你正在做的："+strings.Join(self.Doing, "、"))
	}
	if len(self.Caring) > 0 {
		me = append(me, "你最近在意的："+strings.Join(self.Caring, "、"))
	}

	system := fmt.Sprintf(`%s

%s

你正在回看刚才这段群聊。请判断：这里面有没有你自己真的感兴趣、想记下来回头看看的东西。

规则：
- 只挑具体的东西：一个链接、一个 BV 号、一个话题/关键词；
- 不要挑普通闲聊、表情、客套话、和你无关的争论；
- 最多 2 条；没有就返回空数组，不要为了有结果硬找；
- 只能来自这段聊天，不要编造没出现过的内容；
- 不要提到"系统""任务""工具""模型""prompt"这些词。

只输出 JSON：{"items":[{"kind":"topic|bilibili_link|web_link","content":"...","why":"..."}]}，不要代码块、不要解释。`,
		persona, strings.Join(me, "\n"))

	var lines []string
	for _, m := range msgs {
		nick := strings.TrimSpace(m.SenderName)
		if nick == "" {
			nick = m.SenderID
		}
		text := cleanText(strings.TrimSpace(m.Content), 120)
		if text == "" {
			continue
		}
		lines = append(lines, nick+"："+text)
		if len(lines) >= 15 {
			break
		}
	}
	if len(lines) == 0 {
		return nil, 0, nil
	}

	user := fmt.Sprintf("现在时间：%s\n刚才的群聊：\n%s", now.Format("2006-01-02 15:04"), strings.Join(lines, "\n"))

	resp, err := r.llm.ChatEx([]llm.ChatMessage{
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

	items, ok := parseInterestJSON(content)
	if !ok {
		return nil, tokens, fmt.Errorf("兴趣判断 JSON 解析失败")
	}

	corpus := strings.Join(lines, "\n")
	var out []ChatInterest
	for _, it := range items {
		it.Kind = strings.ToLower(strings.TrimSpace(it.Kind))
		it.Content = strings.TrimSpace(it.Content)
		it.Why = cleanText(it.Why, 60)
		if it.Content == "" {
			continue
		}
		switch it.Kind {
		case "bilibili_link", "web_link":
			if !strings.Contains(corpus, it.Content) {
				continue
			}
		case "topic":
			if len([]rune(it.Content)) < 2 || !supportedBy(it.Content, corpus) {
				continue
			}
		default:
			continue
		}
		out = append(out, it)
		if len(out) >= 2 {
			break
		}
	}
	return out, tokens, nil
}

func parseInterestJSON(raw string) ([]ChatInterest, bool) {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	var payload struct {
		Items []ChatInterest `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &payload); err != nil {
		return nil, false
	}
	return payload.Items, true
}

// ScanInterest 由 Planner 主动调用：带人设回看本群最近的聊天，记录她感兴趣的内容。
func (w *Watcher) ScanInterest(groupID string) ([]string, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}

	w.interestMu.Lock()
	reviewer := w.interestReviewer
	w.interestMu.Unlock()
	if reviewer == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}

	now := time.Now()
	w.recentMu.Lock()
	g := w.recentByGroup[groupID]
	var msgs []platform.Message
	if g != nil {
		msgs = append([]platform.Message(nil), g.Msgs...)
	}
	w.recentMu.Unlock()
	// 只回看别人的发言；自己刚说过的话不参与兴趣判断，避免把自己的话当成新信息。
	if selfQQ := strings.TrimSpace(config.AppConfig.Bot.QQ); selfQQ != "" {
		kept := msgs[:0]
		for _, m := range msgs {
			if m.SenderID != selfQQ {
				kept = append(kept, m)
			}
		}
		msgs = kept
	}
	if len(msgs) < 3 {
		return nil, nil
	}

	self, _ := w.store.Self()
	items, tokens, err := reviewer.Review(context.Background(), self, msgs, now)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 聊天兴趣判断失败", "group", groupID, "error", err)
		return nil, err
	}
	w.recordUsage("interest", tokens)

	var recorded []string
	for _, it := range items {
		st, ok := interestToStimulus(it, groupID)
		if !ok {
			continue
		}
		added, err := w.store.AddStimulus(st)
		if err != nil {
			logger.Sugar.Warnw("[心灵] 记录聊天兴趣失败", "error", err)
			continue
		}
		if added {
			recorded = append(recorded, fmt.Sprintf("[%s] %s", kindCN(it.Kind), it.Content))
		}
	}
	logger.Sugar.Infow("[心灵] 聊天兴趣回看完成",
		"group", groupID, "items", len(items), "recorded", len(recorded), "tokens", tokens)
	return recorded, nil
}

func interestToStimulus(it ChatInterest, groupID string) (Stimulus, bool) {
	st := Stimulus{
		Kind:    it.Kind,
		Context: cleanText(it.Why, 100),
		GroupID: groupID,
		Source:  "interest",
		Status:  "pending",
	}
	if st.Context == "" {
		st.Context = cleanText(it.Content, 100)
	}
	switch it.Kind {
	case "bilibili_link":
		if bv, ok := ParseBVID(it.Content); ok {
			st.URL = "https://www.bilibili.com/video/" + bv
			st.RefID = bv
			return st, true
		}
		st.Kind = "web_link"
		st.URL = it.Content
		st.RefID = "url:" + shortHash(it.Content)
		return st, true
	case "web_link":
		if u := firstWebURL(it.Content); u != "" {
			st.URL = u
			st.RefID = "url:" + shortHash(u)
			return st, true
		}
		return st, false
	case "topic":
		st.Kind = "topic"
		st.Context = cleanText(it.Content, 100)
		st.RefID = "topic:" + shortHash(it.Content)
		return st, true
	default:
		return st, false
	}
}

func kindCN(kind string) string {
	switch kind {
	case "bilibili_link":
		return "B站"
	case "web_link":
		return "网页"
	default:
		return "话题"
	}
}
