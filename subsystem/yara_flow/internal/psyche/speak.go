package psyche

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// SpeakResult 一次主动发言的结果。
type SpeakResult struct {
	Text      string `json:"text"`
	GroupID   string `json:"group_id"`
	GroupName string `json:"group_name"`
	Tokens    int    `json:"tokens"`
}

// SpeakOptions 主动发言的表达约束。默认值由 ApplyConfig 写入，
// 这里只做令牌传递，调用方不传时按默认值兜底。
type SpeakOptions struct {
	MaxLen          int      // 单条最多多少字
	MaxEmoji        int      // <0 不限；0 按默认 1；>0 最多几个
	RepeatWindow    int      // 拿最近几条自己的发言做复读比对
	RepeatThreshold float64  // 3-gram/LCS 重合比例阈值
	BannedPhrases   []string // 套话黑名单
	RecentSelf      []string // 最近自己说过的话（按时间正序）
	// Topic 指定一个"刚看完/刚碰到"的分享主题；为空就是普通主动发言。
	Topic string
}

func (o SpeakOptions) normalized() SpeakOptions {
	if o.MaxLen <= 0 {
		o.MaxLen = 60
	}
	if o.MaxEmoji == 0 {
		o.MaxEmoji = 1
	}
	if o.RepeatWindow <= 0 {
		o.RepeatWindow = 5
	}
	if o.RepeatThreshold <= 0 {
		o.RepeatThreshold = expression.DefaultOverlapThreshold
	}
	if len(o.BannedPhrases) == 0 {
		o.BannedPhrases = expression.DefaultBannedPhrases
	}
	if len(o.RecentSelf) > o.RepeatWindow {
		o.RecentSelf = o.RecentSelf[len(o.RecentSelf)-o.RepeatWindow:]
	}
	return o
}

// Speaker 生成"她自己想说的一句话"。
type Speaker struct {
	llm  llm.LLMProvider
	nick string
}

func NewSpeaker(provider llm.LLMProvider) *Speaker {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	if nick == "" {
		nick = "语瞳"
	}
	return &Speaker{llm: provider, nick: nick}
}

// Generate 结合群聊上下文和当前状态生成一句话。
// 表达规则来自 expression（与回复器同一份），这里只额外做一件事：
// 和最近几条自己的发言做 3-gram/LCS 比对，复读了就重写一次，仍复读则退成平淡短句。
func (s *Speaker) Generate(ctx context.Context, st State, thoughts []Thought, groupName string, recent []string, self SelfCard, now time.Time, mood string, opts SpeakOptions) (string, int, error) {
	if s.llm == nil {
		return "", 0, fmt.Errorf("没有配置思考模型")
	}
	opts = opts.normalized()

	persona := psychePersona(s.nick)
	system := fmt.Sprintf(`%s

你正在看群聊，忽然有点想说话。根据下面的状态和群里的最近对话，自然地说一句。

规则：
- 口语，不要像汇报工作；
- 不要 @ 任何人，不要提"系统""任务""工具""模型""prompt"这些词；
- 不要编造没发生的事；优先接群里正在聊的话题，没人聊了再分享自己刚才看到的、想到的；
- 「群里最近在聊」里以「你：」开头的是你自己刚说过的话，不要重复，也不要当成别人给的新消息再问一遍；
- 不要编造自己的处境（网速、设备、正在做的事），除非上面的状态里明确写了；
- 不要每句都提"我刚看了什么"，像正常人插话一样自然；
- 允许平淡：没意思就短、就平，不要为了热闹硬加戏；
- 直接输出要说的话本身，不要引号、不要解释、不要加前缀。`, persona)
	if strings.TrimSpace(opts.Topic) != "" {
		system += "\n- 这次例外：你刚看完一个东西，可以自然提一句；不要写成观后感汇报，不要强行升华；也可以不提。"
	}

	var lines []string
	if knowledge := selfKnowledge(self); knowledge != "" {
		lines = append(lines, "关于你自己：\n"+knowledge)
	}
	lines = append(lines, fmt.Sprintf("现在时间：%s", now.Format("2006-01-02 15:04")))
	if groupName != "" {
		lines = append(lines, "群："+groupName)
	}
	lines = append(lines, fmt.Sprintf("状态：无聊 %.0f%% / 好奇 %.0f%% / 社交 %.0f%% / 表达 %.0f%% / 精力 %.0f%%",
		st.Boredom*100, st.Curiosity*100, st.Social*100, st.Expression*100, st.Energy*100))
	if mood != "" {
		lines = append(lines, "此刻的心情（来自群聊）："+mood)
	}

	// 用和聊天注入同一行的生活状态：正在做什么、或刚刚做完什么（带标题，不带长篇感受）。
	if line := lifeStateLine(st, now); line != "" {
		lines = append(lines, line)
	}

	var ts []string
	for _, th := range thoughts {
		c := cleanText(th.Content, 60)
		if c == "" {
			continue
		}
		if th.Kind == "speak" {
			ts = append(ts, "· 你刚才在群里说过："+c)
		} else {
			ts = append(ts, "· "+c)
		}
		if len(ts) >= 3 {
			break
		}
	}
	if len(ts) > 0 {
		lines = append(lines, "你最近在想：\n"+strings.Join(ts, "\n"))
	}

	if len(recent) > 0 {
		lines = append(lines, "群里最近在聊：\n"+strings.Join(recent, "\n"))
	}

	if topic := strings.TrimSpace(opts.Topic); topic != "" {
		lines = append(lines, "你刚看完/刚碰到：\n"+cleanText(topic, 400))
	}

	if len(opts.RecentSelf) > 0 {
		var said []string
		for _, t := range opts.RecentSelf {
			if c := cleanText(t, 60); c != "" {
				said = append(said, "· "+c)
			}
		}
		if len(said) > 0 {
			lines = append(lines, "你最近说过（不要换词重说，也不要重复同一个梗）：\n"+strings.Join(said, "\n"))
		}
	}

	// 与回复器同一份表达约束，只在场景上参数化。
	lines = append(lines, expression.Guide(expression.GuideOptions{
		Scene:    expression.SceneSpeak,
		Style:    config.SelectReplyStyle(),
		MaxLen:   opts.MaxLen,
		MaxEmoji: opts.MaxEmoji,
	}))

	userContent := strings.Join(lines, "\n")
	resp, err := s.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: userContent},
	})
	if err != nil {
		return "", 0, err
	}
	tokens := 0
	content := ""
	if resp != nil {
		tokens = resp.PromptTokens + resp.CompletionTokens
		content = resp.Content
	}

	text := cleanSpeakText(content, opts.MaxLen)
	if text == "" {
		return s.fallbackLine(opts), tokens, nil
	}

	// 后处理层：套话 / 复读命中就带着具体原因重写一次；仍不合格就用平淡短句。
	if s.violates(text, opts) {
		hits := expression.FillerHits(text, opts.BannedPhrases)
		overlap := expression.OverlapWithRecent(text, opts.RecentSelf)
		logger.Sugar.Infow("[心灵] 主动发言触发重写", "text", text,
			"filler", hits, "overlap", overlap.Ratio, "phrase", overlap.Phrase, "against", overlap.Against)
		rewritten, extra, err := s.rewrite(ctx, system, userContent, text, opts)
		tokens += extra
		if err == nil && rewritten != "" {
			text = cleanSpeakText(rewritten, opts.MaxLen)
			if text == "" || s.violates(text, opts) {
				logger.Sugar.Infow("[心灵] 重写后仍不合格，改用平淡短句", "rewritten", text)
				text = s.fallbackLine(opts)
			}
		} else {
			logger.Sugar.Infow("[心灵] 重写失败，改用平淡短句", "error", err)
			text = s.fallbackLine(opts)
		}
	}

	// emoji 收敛：最多 MaxEmoji 个；最近 3 条用过的同一个不再用。
	deny := map[string]bool{}
	boundary := 3
	if len(opts.RecentSelf) < boundary {
		boundary = len(opts.RecentSelf)
	}
	for _, prev := range opts.RecentSelf[len(opts.RecentSelf)-boundary:] {
		for _, e := range expression.Emojis(prev) {
			deny[e] = true
		}
	}
	var denied []string
	for e := range deny {
		denied = append(denied, e)
	}
	text = expression.LimitEmoji(text, opts.MaxEmoji, denied...)
	text = strings.TrimSpace(text)
	if text == "" {
		text = s.fallbackLine(opts)
	}
	return text, tokens, nil
}

// violates 判断一句话是否踩了共享约束：套话命中，或与最近发言重合过高。
func (s *Speaker) violates(text string, opts SpeakOptions) bool {
	if len(expression.FillerHits(text, opts.BannedPhrases)) > 0 {
		return true
	}
	overlap := expression.OverlapWithRecent(text, opts.RecentSelf)
	return overlap.Ratio >= opts.RepeatThreshold
}

// rewrite 让模型带着具体原因重写一次：哪句重复、重复的是哪个词、命中了哪些套话。
func (s *Speaker) rewrite(ctx context.Context, system, userContent, previous string, opts SpeakOptions) (string, int, error) {
	var reasons []string
	if hits := expression.FillerHits(previous, opts.BannedPhrases); len(hits) > 0 {
		reasons = append(reasons, "别用这些套话："+strings.Join(hits, "、"))
	}
	overlap := expression.OverlapWithRecent(previous, opts.RecentSelf)
	if overlap.Ratio >= opts.RepeatThreshold {
		phrase := strings.TrimSpace(overlap.Phrase)
		if phrase == "" {
			phrase = "刚才那层意思"
		}
		reasons = append(reasons, fmt.Sprintf("「%s」和最近说过的「%s」重复了", phrase, cleanText(overlap.Against, 50)))
	}
	if len(reasons) == 0 {
		return "", 0, nil
	}

	prompt := userContent + "\n\n你刚才写的是：「" + previous + "」。\n" +
		strings.Join(reasons, "；") + "。\n" +
		"换一个角度，说一件具体的新事（谁、什么、怎么样）；不要复用刚才的词，也不要换词重说同一个梗。" +
		"如果确实没什么可说的，可以平淡地短一句，不用硬凑热闹。只输出要说的话。"
	resp, err := s.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return "", 0, err
	}
	if resp == nil {
		return "", 0, nil
	}
	return resp.Content, resp.PromptTokens + resp.CompletionTokens, nil
}

var speakFallbackLines = []string{
	"嗯，我在看你们聊。",
	"这个话题我插一句：后来呢？",
	"我先记下来，等会儿再说。",
	"听起来挺有意思的。",
	"我先看看，不急着说。",
}

// fallbackLine 选一句平淡、不与最近发言重合的短句。
func (s *Speaker) fallbackLine(opts SpeakOptions) string {
	for _, line := range speakFallbackLines {
		if len(expression.FillerHits(line, opts.BannedPhrases)) > 0 {
			continue
		}
		if expression.OverlapWithRecent(line, opts.RecentSelf).Ratio < opts.RepeatThreshold {
			return line
		}
	}
	return "嗯，我在。"
}

var speakSecretRe = regexp.MustCompile(`(?i)(sk-[a-z0-9]{8,}|token\s*[:=]\s*\S+|password\s*[:=]\s*\S+|[A-Za-z]:\\[^\s]+)`)

// cleanShareText 办公结果发群前的清洗：去掉 @、密钥、绝对路径，压到 300 字。
func cleanShareText(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'“”‘’「」")
	s = strings.ReplaceAll(s, "@", "")
	s = speakSecretRe.ReplaceAllString(s, "…")
	return cleanText(s, 300)
}

// cleanSpeakText 走回复器同一套清洗，再去掉 @、密钥和绝对路径。
func cleanSpeakText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'“”‘’「」")
	s = strings.ReplaceAll(s, "@", "")
	s = speakSecretRe.ReplaceAllString(s, "…")
	cleaned, degenerate := expression.Clean(s, expression.CleanOptions{
		MaxLen:       maxLen,
		MaxSentences: 2,
		Nickname:     config.AppConfig.Bot.Nickname,
	})
	if degenerate {
		return ""
	}
	return strings.TrimSpace(cleaned)
}
