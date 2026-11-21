// Package expression 收拢"怎么把一句话说得像人"的共享约束。
// 回复器和心灵都从这里取提示词口径与后处理规则，避免两个模块各写一套、
// 一边收敛了 emoji 另一边还在放飞。
package expression

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
)

// 说话场景。提示词里只有开场一句按场景换，其余（语气、长度、emoji、不许复述上下文）完全共用。
const (
	SceneReply = "reply"
	SceneSpeak = "speak"
	// ScenePrivate 一对一私聊：和群聊共用长度/emoji/不许复述的底线，
	// 但语气更平淡简短，不接群梗、不分点、不 @ 人。
	ScenePrivate = "private"
	// ScenePost 子智能体代她发布到论坛等公开场合的内容：语气/长度/emoji 与回复共用，
	// 只是开场不说"聊天记录"。
	ScenePost = "post"
)

const (
	// DefaultMaxLen 回复器没有配置长度上限时的兜底。
	DefaultMaxLen = 500
	// DefaultMaxSentences 超长时最多保留几句。
	DefaultMaxSentences = 5
	// DefaultOverlapThreshold 3-gram/LCS 重合比例超过它就算复读。
	DefaultOverlapThreshold = 0.25
)

// DefaultBannedPhrases 是心灵发言默认挡掉的套话。
// 只在主动发言里启用；回复器保持它现在的口径，不因为共享包而改变行为。
var DefaultBannedPhrases = []string{
	"这波属于是",
	"哈哈哈",
	"笑死",
	"真的是",
	"绷不住",
	"家人们谁懂啊",
	"绝了",
}

// GuideOptions 生成"紧贴生成点"的约束段。
type GuideOptions struct {
	Scene        string // SceneReply | SceneSpeak
	Style        string // 回复风格，来自 config.SelectReplyStyle()
	MaxLen       int    // 单条最多多少字；<=0 用 DefaultMaxLen
	MaxEmoji     int    // <0 不额外限定；0 不许带；>0 最多几个
	HasReference bool   // 只有真的带了参考信息才提"参考信息"那句
}

// Guide 是回复器 buildReplyGuide 的共享实现。
// 回复器传 SceneReply，心灵传 SceneSpeak；除了开场一句，口径逐字一致。
func Guide(o GuideOptions) string {
	maxLen := o.MaxLen
	if maxLen <= 0 {
		maxLen = DefaultMaxLen
	}

	var b strings.Builder
	switch o.Scene {
	case SceneSpeak:
		b.WriteString("你要说的是你自己此刻想说的话，不是聊天记录里的一行：不要带名字、时间或「名字：」格式，用你平时的说法")
	case ScenePost:
		b.WriteString("你要发布的是你自己写的一段内容，不是聊天记录里的一行：不要带名字、时间或「名字：」格式，用你平时的说法")
	case ScenePrivate:
		b.WriteString("你正在和对方一对一私聊：日常、口语化、平淡一些，尽量简短；" +
			"不要像群里那样接梗或分点，也不要 @ 任何人；" +
			"只输出你要说的那句话，不要名字、时间、「名字：」前缀、冒号、引号、旁白")
	default:
		b.WriteString("读读上面的聊天记录，把握当前话题，给出你自己的回应，不要复述或改写对方刚说的那句；" +
			"一次只接一个话题；名字后带「(你)」的是你自己，别当回复对象；" +
			"只输出台词本身，不要名字、时间、「名字：」前缀、冒号、引号、旁白；用你平时的说法")
	}
	if style := strings.TrimRight(strings.TrimSpace(o.Style), "。."); style != "" {
		b.WriteString("，")
		b.WriteString(style)
	}
	b.WriteString("，少用 emoji，大多数消息不带，语气靠文字本身表达")
	if o.MaxEmoji >= 0 {
		if o.MaxEmoji == 0 {
			b.WriteString("（不要带 emoji）")
		} else {
			fmt.Fprintf(&b, "（最多 %d 个）", o.MaxEmoji)
		}
	}
	fmt.Fprintf(&b, "。一条回复尽量一两句话说完，最多别超过%d字，长了就分开说。", maxLen)

	if o.HasReference {
		b.WriteString("\n【参考信息】可以参考，视情况而定，不用完全遵守；里面工具、任务这类内部说法别带出来。")
	}
	return b.String()
}

// CleanOptions 后处理参数。
type CleanOptions struct {
	MaxLen       int
	MaxSentences int
	Nickname     string
}

var (
	kaomojiRe     = regexp.MustCompile(`(?:[\(（][\s]*[^\w\s]{1,3}[\s]*[\)）])|[\(（][^\)）]*[^\w\s]{1,3}[^\)）]*[\)）]`)
	voiceMarkerRe = regexp.MustCompile(`\[语音：([^\]]*)\]`)
	bracketRes    = []*regexp.Regexp{
		regexp.MustCompile(`（[^）]*）`),
		regexp.MustCompile(`\([^)]*\)`),
		regexp.MustCompile(`\[[^\]]*\]`),
	}
	spaceRe    = regexp.MustCompile(`\s+`)
	sentenceRe = regexp.MustCompile(`[。！？；\n!?;]+`)
)

// unwrapVoiceMarkers 把 [语音：台词] 还原成台词本身；
// 旧记录 [语音：（台词）] 顺带剥掉紧贴的一层成对圆括号。
func unwrapVoiceMarkers(text string) string {
	return voiceMarkerRe.ReplaceAllStringFunc(text, func(marker string) string {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(marker, "[语音："), "]"))
		for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}} {
			if strings.HasPrefix(inner, pair[0]) && strings.HasSuffix(inner, pair[1]) &&
				len(inner) >= len(pair[0])+len(pair[1]) {
				inner = strings.TrimSpace(inner[len(pair[0]) : len(inner)-len(pair[1])])
			}
		}
		return inner
	})
}

// Clean 是回复器 processReply 的共享实现：去乱码、去名字前缀、折叠复读、
// 保护颜文字、去括号旁白、压空白，再按长度分句/截断。
// degenerate=true 表示整条都是无意义复读，调用方应丢弃。
func Clean(text string, o CleanOptions) (cleaned string, degenerate bool) {
	reply := strings.TrimSpace(text)
	reply = strings.ReplaceAll(reply, "\ufffd", "")

	// 剥离模型抄回来的聊天记录行前缀（[mN]、时间、名字(你)）。
	reply = StripChatLinePrefix(reply, o.Nickname)
	reply = strings.TrimRight(reply, "～~")

	reply, degenerate = SanitizeRepetition(reply)
	if degenerate {
		return "", true
	}

	// 语音占位 [语音：台词] 的台词必须留下：下面的括号规则会把整段方括号内容删掉，
	// 只带这一句的回复就会被清成空（线上日志 raw_content_len=36、reply_len=0）。
	reply = unwrapVoiceMarkers(reply)

	// 颜文字保护：提取后用占位符替换，防止括号处理时误伤。
	kaomojis := kaomojiRe.FindAllString(reply, -1)
	const placeholder = "%%KAOMOJI_%d%%"
	for i, k := range kaomojis {
		reply = strings.Replace(reply, k, fmt.Sprintf(placeholder, i), 1)
	}

	for _, pat := range bracketRes {
		reply = pat.ReplaceAllString(reply, "")
	}
	for i, k := range kaomojis {
		reply = strings.Replace(reply, fmt.Sprintf(placeholder, i), k, 1)
	}

	reply = strings.TrimSpace(reply)
	reply = spaceRe.ReplaceAllString(reply, " ")

	threshold := o.MaxLen
	if threshold <= 0 {
		threshold = DefaultMaxLen
	}
	maxSentences := o.MaxSentences
	if maxSentences <= 0 {
		maxSentences = DefaultMaxSentences
	}

	runes := []rune(reply)
	if len(runes) <= threshold {
		reply = strings.TrimSpace(reply)
		reply = strings.ReplaceAll(reply, "\ufffd", "")
		return reply, false
	}

	sentences := sentenceRe.Split(reply, -1)
	var kept []string
	for _, s := range sentences {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		kept = append(kept, s)
		if len(kept) >= maxSentences {
			break
		}
	}

	if len(kept) == 0 {
		reply = strings.TrimSpace(reply)
		reply = strings.ReplaceAll(reply, "\ufffd", "")
		if len(runes) > threshold {
			reply = string(runes[:threshold])
		}
		return reply, false
	}

	result := strings.TrimSpace(strings.Join(kept, "\n"))
	result = strings.ReplaceAll(result, "\ufffd", "")
	resultRunes := []rune(result)
	if len(resultRunes) > threshold {
		result = string(resultRunes[:threshold])
	}
	return result, false
}

var (
	// 聊天记录短 ID："[m16]"、"[m16, 回复m3]"。
	chatLineIDRe = regexp.MustCompile(`^\[m\d+(?:\s*[,，]\s*回复\s*m?\d+)?\]\s*`)
	// 时间前缀 + 说话人 + 冒号："21:49:52, 语瞳(你): "、"2026-11-10 21:49, 月华: "。
	chatLineStampRe = regexp.MustCompile(`^(?:\d{4}[-/]\d{1,2}[-/]\d{1,2}\s+)?\d{1,2}:\d{2}(?::\d{2})?\s*[,，]\s*[^:：\n]{1,40}?(?:[（(]你[）)])?\s*[:：]\s*`)
	// 带「(你)」标记的任意名字前缀："语瞳(你): "、"月华（你）："。
	chatLineSelfMarkRe = regexp.MustCompile(`^[^:：\n]{1,40}?[（(]你[）)]\s*[:：]\s*`)
	// 引用段后的格式残留："，说："。
	chatLineSayRe = regexp.MustCompile(`^[,，]\s*说\s*[:：]\s*`)
)

// StripChatLinePrefix 剥掉开头的聊天记录行前缀：
// 短 ID、时间 + 说话人、自己的昵称、任意带「(你)」的名字。
// 只处理开头；nickname 为空时仍剥短 ID、时间前缀和「(你)」标记。
func StripChatLinePrefix(text, nickname string) string {
	original := strings.TrimSpace(text)
	s := original
	selfStripped := false
	for i := 0; i < 4; i++ {
		before := s
		s = chatLineIDRe.ReplaceAllString(s, "")
		s = chatLineStampRe.ReplaceAllString(s, "")
		s = chatLineSayRe.ReplaceAllString(s, "")
		// 昵称只剥一层，避免把正文里重复的名字也剥掉。
		if !selfStripped {
			if name := strings.TrimSpace(nickname); name != "" {
				selfNoMark := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `\s*[:：]\s*`)
				selfWithMark := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `\s*[（(]你[）)]\s*[:：]\s*`)
				if next := selfWithMark.ReplaceAllString(s, ""); next != s {
					s, selfStripped = next, true
				} else if next := selfNoMark.ReplaceAllString(s, ""); next != s {
					s, selfStripped = next, true
				}
			}
		}
		if !selfStripped {
			if next := chatLineSelfMarkRe.ReplaceAllString(s, ""); next != s {
				s, selfStripped = next, true
			}
		}
		s = strings.TrimSpace(s)
		if s == before {
			break
		}
	}
	if s == "" {
		// 整条只有前缀时返回空串，交给上层按空回复重试。
		if strings.TrimSpace(original) != "" {
			return ""
		}
		return original
	}
	return s
}

// ---------- 退化复读 ----------

const (
	maxRuneRun         = 12
	keptRuneRun        = 4
	repeatedPatternMin = 6
	degenerateMinRunes = 30
)

// KeptRuneRun 是连续同字折叠后保留的字符数，供包外测试核对。
const KeptRuneRun = keptRuneRun

// SanitizeRepetition 折叠模型退化后的重复输出。
// 返回清理后的文本；degenerate=true 表示整条都是无意义复读，调用方应丢弃。
func SanitizeRepetition(text string) (string, bool) {
	runes := []rune(text)
	if len(runes) < maxRuneRun {
		return text, false
	}

	distinct := make(map[rune]struct{})
	for _, r := range runes {
		if !unicode.IsSpace(r) {
			distinct[r] = struct{}{}
		}
	}
	if len(distinct) <= 2 && len(runes) >= degenerateMinRunes {
		return "", true
	}
	return collapseRepeatedPattern(collapseRuneRuns(text)), false
}

func collapseRuneRuns(s string) string {
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(runes); {
		j := i + 1
		for j < len(runes) && runes[j] == runes[i] {
			j++
		}
		if n := j - i; n > maxRuneRun {
			b.WriteString(string(runes[i : i+keptRuneRun]))
			b.WriteString("…")
		} else {
			b.WriteString(string(runes[i:j]))
		}
		i = j
	}
	return b.String()
}

func collapseRepeatedPattern(s string) string {
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(runes); {
		matched := false
		for p := 2; p <= 8 && i+2*p <= len(runes); p++ {
			reps := 1
			for i+(reps+1)*p <= len(runes) && runesEqual(runes[i:i+p], runes[i+reps*p:i+(reps+1)*p]) {
				reps++
			}
			if reps >= repeatedPatternMin {
				b.WriteString(string(runes[i : i+2*p]))
				b.WriteString("…")
				i += reps * p
				matched = true
				break
			}
		}
		if !matched {
			b.WriteRune(runes[i])
			i++
		}
	}
	return b.String()
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---------- emoji ----------

// isEmojiBase 判断一个 rune 是不是 emoji 的主体。
func isEmojiBase(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x2B00 && r <= 0x2BFF:
		return true
	case r == 0x203C || r == 0x2049 || r == 0x2122 || r == 0x2139 || r == 0x3030 || r == 0x303D:
		return true
	case r == 0x00A9 || r == 0x00AE || r == 0x3297 || r == 0x3299:
		return true
	}
	return false
}

func isEmojiModifier(r rune) bool {
	switch {
	case r == 0xFE0F || r == 0xFE0E || r == 0x200D || r == 0x20E3:
		return true
	case r >= 0x1F3FB && r <= 0x1F3FF: // 肤色
		return true
	}
	return false
}

type emojiSpan struct{ start, end int } // rune 下标，左闭右开

func emojiSpans(runes []rune) []emojiSpan {
	var spans []emojiSpan
	for i := 0; i < len(runes); {
		if !isEmojiBase(runes[i]) {
			i++
			continue
		}
		start := i
		i++
		for i < len(runes) && (isEmojiModifier(runes[i]) || (runes[i] >= 0x1F3FB && runes[i] <= 0x1F3FF)) {
			// ZWJ 后如果还有主体，继续吃进同一个组合。
			if runes[i] == 0x200D && i+1 < len(runes) && isEmojiBase(runes[i+1]) {
				i++
			}
			i++
		}
		// 区域旗帜：两个 Regional Indicator 算一面旗。
		if i < len(runes) && runes[start] >= 0x1F1E6 && runes[start] <= 0x1F1FF &&
			runes[i] >= 0x1F1E6 && runes[i] <= 0x1F1FF {
			i++
		}
		spans = append(spans, emojiSpan{start: start, end: i})
	}
	return spans
}

// CountEmoji 统计 emoji 数量（组合字符算一个）。
func CountEmoji(text string) int {
	return len(emojiSpans([]rune(text)))
}

// Emojis 返回文本里出现过的 emoji（组合字符算一个），用于"近几条别重复用同一个"。
func Emojis(text string) []string {
	runes := []rune(text)
	spans := emojiSpans(runes)
	out := make([]string, 0, len(spans))
	for _, sp := range spans {
		out = append(out, string(runes[sp.start:sp.end]))
	}
	return out
}

// LimitEmoji 把 emoji 收敛到最多 max 个。<0 不处理；0 全部去掉。
// deny 里的 emoji 一律去掉（用于"连续 3 条内不重复同一个"）。
func LimitEmoji(text string, max int, deny ...string) string {
	if max < 0 && len(deny) == 0 {
		return text
	}
	denied := make(map[string]bool, len(deny))
	for _, d := range deny {
		if d != "" {
			denied[d] = true
		}
	}

	runes := []rune(text)
	spans := emojiSpans(runes)
	if len(spans) == 0 {
		return text
	}

	var b strings.Builder
	b.Grow(len(text))
	prev := 0
	kept := 0
	changed := false
	for _, sp := range spans {
		b.WriteString(string(runes[prev:sp.start]))
		piece := string(runes[sp.start:sp.end])
		switch {
		case denied[piece]:
			changed = true
		case max >= 0 && kept >= max:
			changed = true
		default:
			b.WriteString(piece)
			kept++
		}
		prev = sp.end
	}
	b.WriteString(string(runes[prev:]))
	if !changed {
		return text
	}

	s := b.String()
	s = strings.ReplaceAll(s, "\u200d", "")
	s = strings.ReplaceAll(s, "\ufe0f", "")
	s = strings.ReplaceAll(s, "\ufe0e", "")
	// 去掉 emoji 后常留下多余空格/标点，压一下。
	s = spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	s = strings.TrimSpace(s)
	return s
}

// ---------- 复读检测 ----------

// OverlapResult 一句话与最近发言的最大重合。
type OverlapResult struct {
	Ratio    float64 // 3-gram 重合率与 LCS 重合率取大
	TriRatio float64
	LCSRatio float64
	Phrase   string // 最长公共子串，用来告诉模型"重复的是这个词"
	Against  string // 和哪一条最像
}

// OverlapWithRecent 把候选发言与最近几条自己的发言做 3-gram + LCS 比对。
func OverlapWithRecent(candidate string, recent []string) OverlapResult {
	c := normalizeForCompare(candidate)
	if len(c) == 0 {
		return OverlapResult{}
	}
	cGrams := trigramSet(c)
	best := OverlapResult{}
	for _, r := range recent {
		rr := normalizeForCompare(r)
		if len(rr) == 0 {
			continue
		}
		shared := 0
		if len(cGrams) > 0 {
			rGrams := trigramSet(rr)
			for g := range cGrams {
				if rGrams[g] {
					shared++
				}
			}
		}
		tri := 0.0
		if len(cGrams) > 0 {
			tri = float64(shared) / float64(len(cGrams))
		}
		lcsRatio := float64(lcsLength(c, rr)) / float64(len(c))
		score := math.Max(tri, lcsRatio)
		if score > best.Ratio {
			best = OverlapResult{
				Ratio:    score,
				TriRatio: tri,
				LCSRatio: lcsRatio,
				Phrase:   longestCommonSubstring(c, rr),
				Against:  r,
			}
		}
	}
	return best
}

func normalizeForCompare(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return out
}

func trigramSet(runes []rune) map[string]bool {
	set := make(map[string]bool, len(runes))
	if len(runes) < 3 {
		return set
	}
	for i := 0; i+3 <= len(runes); i++ {
		set[string(runes[i:i+3])] = true
	}
	return set
}

func lcsLength(a, b []rune) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
			} else if prev[j] > cur[j-1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func longestCommonSubstring(a, b []rune) string {
	if len(a) == 0 || len(b) == 0 {
		return ""
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	bestLen, bestEnd := 0, 0
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > bestLen {
					bestLen = cur[j]
					bestEnd = i
				}
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
	}
	if bestLen == 0 {
		return ""
	}
	return string(a[bestEnd-bestLen : bestEnd])
}

// FillerHits 返回命中的套话。黑名单为空时返回 nil。
func FillerHits(text string, banned []string) []string {
	var hits []string
	for _, p := range banned {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(text, p) {
			hits = append(hits, p)
		}
	}
	return hits
}
