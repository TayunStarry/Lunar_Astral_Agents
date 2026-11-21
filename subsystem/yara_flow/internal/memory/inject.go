package memory

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"YaraFlow/internal/logger"
)

// 注入跳过原因，便于日志区分「没触发」与「触发了但没内容」。
const (
	skipDisabled  = "disabled"
	skipNoScope   = "no_scope"
	skipNoTrigger = "no_trigger"
	skipEmpty     = "empty"
	skipDedupe    = "dedupe"
	skipFailed    = "recall_failed"
)

// recallCues 回溯指代：出现即认为当前消息在指向旧事。
var recallCues = []string{"上次", "之前", "那天", "还记得", "我说过", "后来", "以前", "刚才", "回忆一下", "记不记得"}

// attributeWords 人物属性/关系/约定类词，用于判定「是否在问某人」。
var attributeWords = []string{
	"喜欢", "讨厌", "住哪", "住在", "在哪", "叫什么", "名字", "多大", "年龄",
	"做什么", "工作", "关系", "宠物", "约定", "答应",
}

// questionMarkers 疑问标记。
var questionMarkers = []string{"?", "？", "吗", "呢", "什么", "谁", "哪", "怎么", "为什么", "多少"}

// BuildInjection 构建被动注入块。
// 不满足触发条件时不产生任何 token。
func (m *Memory) BuildInjection(ctx context.Context, req InjectionRequest) (Injection, error) {
	if !m.cfg.Inject.Enabled {
		return skipped(skipDisabled), nil
	}
	if req.Scope.String() == "" {
		return skipped(skipNoScope), nil
	}
	turn := m.nextTurn(req.SessionID, req.Turn)
	if !shouldRecall(req.Query) {
		return skipped(skipNoTrigger), nil
	}

	// 事实与情景分开召回：一次合并召回会让高分的单一类型挤占另一类的名额，
	// 与预算（3 事实 + 2 情景）对不上。查询向量有缓存，两次召回只调一次嵌入。
	base := RecallRequest{
		Query:            req.Query,
		Scope:            req.Scope,
		PersonID:         req.PersonID,
		NoRecentFallback: !allowRecentFallback(req.Query),
	}
	factReq := base
	factReq.Kinds = []Kind{KindFact}
	factReq.TopK = m.cfg.Inject.MaxFacts * 3
	episodeReq := base
	episodeReq.Kinds = []Kind{KindEpisode}
	episodeReq.TopK = m.cfg.Inject.MaxEpisodes * 2
	// 群聊里的事实和经历属于全体成员，不按当前说话人过滤；
	// 但“我的/我在/我喜欢”这类问题必须优先当前说话人，否则会拿全群的答案。
	if req.Scope.Kind == "group" {
		if !isFirstPersonQuery(req.Query) {
			factReq.PersonID = ""
			episodeReq.PersonID = ""
		}
	}

	facts, err := m.Recall(ctx, factReq)
	if err != nil {
		return skipped(skipFailed), err
	}
	episodes, err := m.Recall(ctx, episodeReq)
	if err != nil {
		return skipped(skipFailed), err
	}
	// 原文通道默认关闭；只有明确问“原话/上次说/聊天记录”时才开。
	rawBudget := m.cfg.Inject.MaxRaw
	if wantsRawRecall(req.Query) && rawBudget < 2 {
		rawBudget = 2
	}
	var raws []RecallItem
	if rawBudget > 0 {
		rawReq := base
		rawReq.Kinds = []Kind{KindRaw}
		rawReq.TopK = rawBudget * 2
		raws, err = m.Recall(ctx, rawReq)
		if err != nil {
			logger.Sugar.Debugw("[记忆] 原文召回失败", "error", err)
		}
	}
	facts = m.filterInjectionQuality(facts)
	episodes = m.filterInjectionQuality(episodes)
	raws = m.filterInjectionQuality(raws)
	items := fuseInjectionChannels(facts, episodes, raws,
		injectionFusionWeights(req.Query), m.cfg.Recall.Fusion.RRFK)
	if len(items) == 0 {
		return skipped(skipEmpty), nil
	}

	items = m.filterFresh(req.SessionID, turn, items)
	if len(items) == 0 {
		return skipped(skipDedupe), nil
	}

	// 注入事实时把 QQ 号换成昵称，拿不到才用原 id。
	personIDs := make([]string, 0, 4)
	for _, it := range items {
		if it.Kind == KindFact && it.PersonID != "" && it.PersonID != req.PersonID {
			personIDs = append(personIDs, it.PersonID)
		}
	}
	names, err := m.DisplayNames(ctx, personIDs)
	if err != nil {
		logger.Sugar.Debugw("[记忆] 昵称解析失败，注入退回原始 id", "error", err)
	}
	text, used := m.renderInjection(req.PersonID, names, items, rawBudget)
	if text == "" {
		return skipped(skipEmpty), nil
	}
	m.markInjected(req.SessionID, turn, used)

	ids := make([]int64, 0, len(used))
	for _, it := range used {
		ids = append(ids, it.ID)
	}
	return Injection{Text: text, ItemIDs: ids}, nil
}

// shouldRecall 确定性触发判定（不抽取事实，只判断「这轮该不该查记忆」）。
func shouldRecall(query string) bool {
	q := strings.TrimSpace(query)
	if q == "" || isGreetingOnly(q) {
		return false
	}
	runes := []rune(q)
	// 过短且无疑问标记：语气词/短回复，不值得花一次召回。
	if len(runes) < 6 && !containsAny(q, questionMarkers) {
		return false
	}
	if containsAny(q, recallCues) {
		return true
	}
	return containsAny(q, questionMarkers) && containsAny(q, attributeWords)
}

// rawRecallCues 只有明确指向“原话/聊天记录”的问题，才允许取聊天原文。
var rawRecallCues = []string{"原话", "上次说", "之前那句", "我说过", "聊天记录", "翻一下", "原句", "怎么说的"}

func wantsRawRecall(q string) bool {
	return containsAny(strings.TrimSpace(q), rawRecallCues)
}

// isFirstPersonQuery 判断问题是不是在问“我”的事。
// 是的话，群聊召回要保留当前说话人，不能把全群的事实一起端上来。
func isFirstPersonQuery(q string) bool {
	return containsAny(strings.TrimSpace(q), []string{
		"我的", "我在", "我是", "我叫", "我今年", "我住", "我用", "我最近",
		"我喜欢", "我讨厌", "我养", "我买", "我换", "我记得", "我上次",
	})
}

// isGreetingOnly 纯问候/语气词/表情：去掉空白、标点与符号后只剩固定寒暄词。
func isGreetingOnly(q string) bool {
	var b strings.Builder
	for _, r := range q {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.ToLower(b.String())
	if s == "" {
		return true
	}
	switch s {
	case "在吗", "你好", "您好", "早上好", "中午好", "晚上好", "晚安", "早安",
		"哈", "哈哈", "哈哈哈", "嗯", "哦", "好", "嗨", "hi", "hello":
		return true
	}
	return false
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// maxInjectEpisodeRunes 过长的旧情景不注入（新写入已被截到 60 字）。
const maxInjectEpisodeRunes = 120

// filterInjectionQuality 过滤旧库里的超长情景。
func (m *Memory) filterInjectionQuality(items []RecallItem) []RecallItem {
	out := items[:0]
	for _, it := range items {
		if it.Kind == KindEpisode {
			if len([]rune(it.Text)) > maxInjectEpisodeRunes {
				continue
			}
		}
		if it.Kind == KindRaw && len([]rune(it.Text)) > 160 {
			continue
		}
		out = append(out, it)
	}
	return out
}

// factKeyOf 从 "key：value" 里取出 key，用于同键条数限制。
func factKeyOf(text string) string {
	if i := strings.Index(text, "："); i > 0 {
		return text[:i]
	}
	return text
}

// injectHeader 注入块抬头：明确这是内部参考、不要逐字复述、冲突时以当前对话为准。
const injectHeader = "【记忆参考（内部使用）】\n" +
	"以下内容是检索到的片段，只用于理解背景，不要逐字复述给用户。\n" +
	"与当前对话冲突时，以当前对话为准。"

// renderInjection 按预算渲染注入文本；返回实际装入的条目。
// 规则：事实最多 MaxFacts 条、同一人最多 2 条，情景最多 MaxEpisodes 条，
// 同一段文字只出现一次；总字符超预算时整条丢弃尾部，不截断单条。
func (m *Memory) renderInjection(reqPersonID string, names map[string]string, items []RecallItem, maxRaw int) (string, []RecallItem) {
	maxFacts := m.cfg.Inject.MaxFacts
	maxEpisodes := m.cfg.Inject.MaxEpisodes
	maxChars := m.cfg.Inject.MaxChars

	m.mu.Lock()
	botID := m.botID
	m.mu.Unlock()

	factCount := 0
	episodeCount := 0
	rawCount := 0
	perPerson := make(map[string]int)
	perKey := make(map[string]int)
	seenText := make(map[string]bool, len(items))
	used := make([]RecallItem, 0, len(items))

	lines := make([]string, 0, maxFacts+maxEpisodes)
	usedChars := len([]rune(injectHeader)) + 2

	for _, it := range items {
		textKey := normalizeFactValue(it.Text)
		if textKey != "" && seenText[textKey] {
			continue
		}
		var line string
		switch it.Kind {
		case KindFact:
			if factCount >= maxFacts {
				continue
			}
			if perPerson[it.PersonID] >= 2 {
				continue
			}
			key := factKeyOf(it.Text)
			if perKey[it.PersonID+"|"+key] >= 2 {
				continue
			}
			if botID != "" && it.PersonID == botID {
				line = fmt.Sprintf("- 关于你自己：%s（%s）", truncateRunes(it.Text, 80), formatRelativeDate(it.EventTS))
			} else {
				line = fmt.Sprintf("- 事实：%s%s（%s）",
					personPrefix(reqPersonID, it.PersonID, names), truncateRunes(it.Text, 80), formatRelativeDate(it.EventTS))
			}
			factCount++
			perPerson[it.PersonID]++
			perKey[it.PersonID+"|"+key]++
		case KindEpisode:
			if episodeCount >= maxEpisodes {
				continue
			}
			line = fmt.Sprintf("- 经历：%s（%s）", it.Text, formatRelativeDate(it.EventTS))
			episodeCount++
		case KindRaw:
			if maxRaw <= 0 || rawCount >= maxRaw {
				continue
			}
			line = fmt.Sprintf("- 原话：%s（%s）", truncateRunes(it.Text, 100), formatRelativeDate(it.EventTS))
			rawCount++
		default:
			continue
		}
		n := len([]rune(line)) + 1 // 换行
		if usedChars+n > maxChars {
			break
		}
		usedChars += n
		lines = append(lines, line)
		used = append(used, it)
		if textKey != "" {
			seenText[textKey] = true
		}
	}

	if len(lines) == 0 {
		return "", nil
	}
	// 标明是内部参考，避免模型把检索片段当作用户原话复述。
	return injectHeader + "\n\n" + strings.Join(lines, "\n"), used
}

func personPrefix(reqPersonID, personID string, names map[string]string) string {
	if personID == "" || personID == reqPersonID {
		return ""
	}
	if name := strings.TrimSpace(names[personID]); name != "" {
		return "[" + name + "] "
	}
	return "[" + personID + "] "
}

// formatRelativeDate 注入时用相对时间：今天/昨天/N 天前，超过两周写日期。
func formatRelativeDate(ms int64) string {
	if ms <= 0 {
		return "时间未知"
	}
	t := time.UnixMilli(ms).Local()
	now := time.Now().Local()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	start := time.Date(y1, m1, d1, 0, 0, 0, 0, t.Location())
	today := time.Date(y2, m2, d2, 0, 0, 0, 0, now.Location())
	days := int(today.Sub(start).Hours() / 24)
	switch {
	case days <= 0:
		return "今天"
	case days == 1:
		return "昨天"
	case days == 2:
		return "前天"
	case days <= 14:
		return fmt.Sprintf("%d天前", days)
	default:
		return t.Format("2006-01-02")
	}
}

// filterFresh 过滤最近 DedupeTurns 轮内已注入过的条目。
func (m *Memory) filterFresh(sessionID string, turn int, items []RecallItem) []RecallItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(sessionID)
	out := make([]RecallItem, 0, len(items))
	for _, it := range items {
		if last, ok := st.seen[itemKey(it)]; ok && turn-last < m.cfg.Inject.DedupeTurns {
			continue
		}
		out = append(out, it)
	}
	return out
}

// markInjected 记录本轮实际注入的条目与轮次。
func (m *Memory) markInjected(sessionID string, turn int, items []RecallItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(sessionID)
	for _, it := range items {
		st.seen[itemKey(it)] = turn
	}
}

func skipped(reason string) Injection {
	return Injection{Skipped: true, SkipReason: reason}
}
