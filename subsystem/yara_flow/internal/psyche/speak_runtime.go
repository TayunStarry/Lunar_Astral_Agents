package psyche

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// groupChat 内存里保留的最近群聊片段，只用于主动发言时看上下文。
type groupChat struct {
	Name   string
	Msgs   []platform.Message
	LastAt int64
}

func (w *Watcher) recordRecent(msg platform.Message) {
	content := strings.TrimSpace(msg.Content)
	if content == "" {
		return
	}
	gid := msg.GroupID
	if gid == "" {
		gid = "private_" + msg.SenderID
	}

	w.recentMu.Lock()
	defer w.recentMu.Unlock()

	c := w.recentByGroup[gid]
	if c == nil {
		c = &groupChat{}
		w.recentByGroup[gid] = c
	}
	if msg.GroupName != "" {
		c.Name = msg.GroupName
	}
	c.LastAt = time.Now().Unix()
	c.Msgs = append(c.Msgs, msg)
	if len(c.Msgs) > maxRecentMsgsPerGroup {
		c.Msgs = c.Msgs[len(c.Msgs)-maxRecentMsgsPerGroup:]
	}

	// 只保留有限个活跃群，避免长期运行内存膨胀。
	if len(w.recentByGroup) > maxTrackedGroups {
		var oldestID string
		var oldestAt int64 = 1 << 62
		for id, g := range w.recentByGroup {
			if g.LastAt < oldestAt {
				oldestAt = g.LastAt
				oldestID = id
			}
		}
		if oldestID != "" {
			delete(w.recentByGroup, oldestID)
		}
	}
}

type speakTarget struct {
	ID   string
	Name string
	Msgs []platform.Message
}

// pickSpeakGroup 选一个最近活跃的群：越新、消息越多，分数越高。
func (w *Watcher) pickSpeakGroup(now time.Time) *speakTarget {
	list := w.rankedSpeakGroups(now)
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

// rankedSpeakGroups 按活跃度从高到低返回候选群；主动发言遇到配额/间隔时
// 可以顺着这张表换下一个群，而不是只盯着得分最高的那个。
func (w *Watcher) rankedSpeakGroups(now time.Time) []*speakTarget {
	w.recentMu.Lock()
	defer w.recentMu.Unlock()

	type scored struct {
		target *speakTarget
		score  float64
	}
	list := make([]scored, 0, len(w.recentByGroup))
	for id, g := range w.recentByGroup {
		// 主动私聊需要亲密度数据，这一版先只做群聊。
		if strings.HasPrefix(id, "private_") {
			continue
		}
		age := now.Unix() - g.LastAt
		if age > 45*60 {
			continue
		}
		recency := 1 - float64(age)/float64(45*60)
		volume := float64(len(g.Msgs)) / float64(maxRecentMsgsPerGroup)
		list = append(list, scored{
			target: &speakTarget{ID: id, Name: g.Name, Msgs: append([]platform.Message(nil), g.Msgs...)},
			score:  0.6*recency + 0.4*volume,
		})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	out := make([]*speakTarget, len(list))
	for i := range list {
		out[i] = list[i].target
	}
	return out
}

// speakTargetEligible 判断这个群现在能不能主动开口：群配额、同群间隔、
// 最近有没有真人说话、以及自己是不是刚说过。
func (w *Watcher) speakTargetEligible(target *speakTarget, now time.Time, perGroup, minInterval int) bool {
	if target == nil || target.ID == "" {
		return false
	}
	if n, _ := w.store.CountActs("speak", target.ID, startOfDay(now)); n >= perGroup {
		return false
	}
	if last, _ := w.store.LastActAt("speak", target.ID); last > 0 && now.Unix()-last < int64(minInterval) {
		return false
	}

	selfQQ := strings.TrimSpace(config.AppConfig.Bot.QQ)
	humanCount := 0
	lastSelfAt := int64(0)
	for _, m := range target.Msgs {
		isSelf := m.FromBot || (selfQQ != "" && m.SenderID == selfQQ)
		if isSelf {
			if ts := m.Timestamp / 1000; ts > lastSelfAt {
				lastSelfAt = ts
			}
			continue
		}
		if strings.TrimSpace(m.SenderName) != "" || m.SenderID != "" {
			humanCount++
		}
	}
	// 群里最近没有别人说话，就别对着空气自言自语。
	if humanCount == 0 {
		return false
	}
	// 刚在群里说过话（含普通回复），至少隔 5 分钟再自己开口。
	if lastSelfAt > 0 && now.Unix()-lastSelfAt < 300 {
		return false
	}
	return true
}

// groupDirectory 给办公看的"可分享群"清单：群号 + 群名 + 最近活跃时间。
// 只列最近有消息的群，不假装知道平台上的所有群。
func (w *Watcher) groupDirectory(limit int) string {
	if limit <= 0 {
		limit = 8
	}
	w.recentMu.Lock()
	type item struct {
		id, name string
		lastAt   int64
	}
	var list []item
	for id, g := range w.recentByGroup {
		if id == "" || strings.HasPrefix(id, "private_") {
			continue
		}
		list = append(list, item{id: id, name: g.Name, lastAt: g.LastAt})
	}
	w.recentMu.Unlock()
	if len(list) == 0 {
		return ""
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].lastAt > list[j].lastAt })
	var b strings.Builder
	for i, it := range list {
		if i >= limit {
			break
		}
		name := strings.TrimSpace(it.name)
		if name == "" {
			name = "（群名未知）"
		}
		fmt.Fprintf(&b, "· %s %s\n", it.id, name)
	}
	return strings.TrimSpace(b.String())
}

// resolveShareGroup 把模型给的 target_group（群号或群名）落成真实群号。
// 找不到就返回 false，调用方回退到来源群；绝不往一个不存在的群号乱发。
func (w *Watcher) resolveShareGroup(raw, source string) (string, bool) {
	raw = strings.TrimSpace(raw)
	source = strings.TrimSpace(source)
	if raw == "" {
		return source, true
	}
	if raw == source {
		return source, true
	}
	w.recentMu.Lock()
	defer w.recentMu.Unlock()
	if g := w.recentByGroup[raw]; g != nil {
		return raw, true
	}
	probe := normalizeThought(raw)
	if probe == "" {
		return "", false
	}
	bestID := ""
	var bestAt int64
	for id, g := range w.recentByGroup {
		if id == "" || strings.HasPrefix(id, "private_") {
			continue
		}
		name := normalizeThought(g.Name)
		if name == "" {
			continue
		}
		if name != probe && !strings.Contains(name, probe) {
			continue
		}
		if g.LastAt > bestAt {
			bestID, bestAt = id, g.LastAt
		}
	}
	if bestID == "" {
		return "", false
	}
	return bestID, true
}

func (w *Watcher) targetByID(groupID string) *speakTarget {
	w.recentMu.Lock()
	defer w.recentMu.Unlock()
	g := w.recentByGroup[groupID]
	if g == nil {
		return &speakTarget{ID: groupID}
	}
	return &speakTarget{ID: groupID, Name: g.Name, Msgs: append([]platform.Message(nil), g.Msgs...)}
}

// hasRecentGroup 这个群最近有没有被观察到；用于分享时优先回“有上下文的群”。
func (w *Watcher) hasRecentGroup(groupID string) bool {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	w.recentMu.Lock()
	defer w.recentMu.Unlock()
	_, ok := w.recentByGroup[groupID]
	return ok
}

func startOfDay(t time.Time) int64 {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location()).Unix()
}

// SpeakNow 让她主动说一句。manual=true 时跳过配额与间隔限制（供 WebUI 验证）。
func (w *Watcher) SpeakNow(ctx context.Context, groupID string, manual bool) (*SpeakResult, error) {
	return w.speakNow(ctx, groupID, "", manual)
}

// SpeakAbout 在指定群就某个刚看到的东西说一句（例如看完群里的视频回一句）。
// groupID 为空时退回普通主动发言；topic 会作为"刚看完/刚碰到"的上下文交给生成器。
func (w *Watcher) SpeakAbout(ctx context.Context, groupID, topic string, manual bool) (*SpeakResult, error) {
	return w.speakNow(ctx, groupID, topic, manual)
}

func (w *Watcher) speakNow(ctx context.Context, groupID, topic string, manual bool) (*SpeakResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}

	w.stateMu.Lock()
	spk := w.speaker
	send := w.speakFn
	w.stateMu.Unlock()
	if spk == nil || send == nil {
		return nil, fmt.Errorf("主动发言未配置")
	}

	w.speakMu.Lock()
	if w.speaking {
		w.speakMu.Unlock()
		return nil, ErrSpeakBusy
	}
	w.speaking = true
	w.speakMu.Unlock()
	defer func() {
		w.speakMu.Lock()
		w.speaking = false
		w.speakMu.Unlock()
	}()

	now := time.Now()
	today := startOfDay(now)

	w.stateMu.Lock()
	enabled := w.speakEnabled
	perGroup := w.speakPerGroupDaily
	globalLimit := w.speakGlobalDaily
	minInterval := w.speakMinIntervalSec
	maxLen := w.speakMaxLen
	maxEmoji := w.speakMaxEmoji
	repeatWindow := w.speakRepeatWindow
	repeatThreshold := w.speakRepeatThreshold
	banned := append([]string(nil), w.speakBanned...)
	w.stateMu.Unlock()

	if !manual && !enabled {
		return nil, nil
	}
	if !manual {
		global, _ := w.store.CountActs("speak", "", today)
		if global >= globalLimit {
			return nil, nil
		}
	}

	// 指定群时优先它；它今天说满了/刚说过/没真人说话，就顺着活跃度换下一个群。
	// 看视频后的分享也走这条路：来源群优先，不可用时回落到别的活跃群。
	var candidates []*speakTarget
	if groupID != "" {
		candidates = append(candidates, w.targetByID(groupID))
		if !manual {
			candidates = append(candidates, w.rankedSpeakGroups(now)...)
		}
	} else {
		candidates = w.rankedSpeakGroups(now)
	}

	var target *speakTarget
	seenGroups := make(map[string]bool)
	for _, cand := range candidates {
		if cand == nil || cand.ID == "" || seenGroups[cand.ID] {
			continue
		}
		seenGroups[cand.ID] = true
		if manual || w.speakTargetEligible(cand, now, perGroup, minInterval) {
			target = cand
			break
		}
	}
	if target == nil {
		if manual {
			return nil, fmt.Errorf("最近没有活跃的群，暂时没地方说话")
		}
		return nil, nil
	}

	st := w.store.Current()
	// "你最近在想"只放非发言念头；自己说过的话统一放到 RecentSelf，
	// 避免同一句在提示词里出现两遍。
	allThoughts, _ := w.store.Thoughts(12)
	thoughts := make([]Thought, 0, 3)
	for _, th := range allThoughts {
		if th.Kind == "speak" {
			continue
		}
		thoughts = append(thoughts, th)
		if len(thoughts) >= 3 {
			break
		}
	}
	selfQQ := strings.TrimSpace(config.AppConfig.Bot.QQ)
	recent := make([]string, 0, len(target.Msgs))
	for _, m := range target.Msgs {
		isSelf := m.FromBot || (selfQQ != "" && m.SenderID == selfQQ)
		nick := strings.TrimSpace(m.SenderName)
		if isSelf {
			nick = "你"
		}
		if nick == "" {
			nick = m.SenderID
		}
		if text := cleanText(strings.TrimSpace(m.Content), 80); text != "" {
			recent = append(recent, nick+"："+text)
		}
	}

	start := time.Now()
	self, _ := w.store.Self()
	opts := SpeakOptions{
		MaxLen:          maxLen,
		MaxEmoji:        maxEmoji,
		RepeatWindow:    repeatWindow,
		RepeatThreshold: repeatThreshold,
		BannedPhrases:   banned,
		RecentSelf:      w.recentSpeakTexts(repeatWindow),
		Topic:           topic,
	}
	text, tokens, err := spk.Generate(ctx, st, thoughts, target.Name, recent, self, now, w.moodLabel(), opts)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 主动发言生成失败", "error", err, "group", target.ID)
		return nil, err
	}

	duration := time.Since(start).Milliseconds()
	if err := send(target.ID, text); err != nil {
		_, _ = w.insertAct(Act{
			Activity: "speak", Target: target.ID, Title: target.Name, Note: text,
			OK: false, Tokens: tokens, DurationMS: duration, Error: err.Error(),
		})
		return nil, err
	}

	_, _ = w.insertAct(Act{
		Activity: "speak", Target: target.ID, Title: target.Name, Note: text,
		OK: true, Tokens: tokens, DurationMS: duration,
	})
	w.applySpeakSatisfaction()
	w.addThought("speak", text)
	logger.Sugar.Infow("[心灵] 主动发言", "group", target.ID, "group_name", target.Name, "text", text)

	w.stateMu.Lock()
	observer := w.selfSpeakObserver
	w.stateMu.Unlock()
	if observer != nil {
		go observer(target.ID, text)
	}
	return &SpeakResult{Text: text, GroupID: target.ID, GroupName: target.Name, Tokens: tokens}, nil
}

func (w *Watcher) applySpeakSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	expression := clamp01(st.Expression - 0.35)
	social := clamp01(st.Social - 0.15)
	_ = w.store.SaveDrives(st.Energy, st.Boredom, st.Curiosity, social, expression, st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// recentSpeakTexts 取最近几条自己真在群里说过的话（按时间正序）。
// 用念头表里的 speak 记录，不需要额外建一张"发言历史"表。
func (w *Watcher) recentSpeakTexts(limit int) []string {
	if limit <= 0 {
		limit = 5
	}
	thoughts, err := w.store.Thoughts(limit * 4)
	if err != nil {
		return nil
	}
	out := make([]string, 0, limit)
	for _, th := range thoughts {
		if th.Kind != "speak" {
			continue
		}
		if c := strings.TrimSpace(th.Content); c != "" {
			out = append(out, c)
			if len(out) >= limit {
				break
			}
		}
	}
	// Thoughts 是倒序，这里翻成正序，方便提示词按"越早越前"排。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// SpeakQuota 返回今日主动发言用量，供 WebUI 展示。
func (w *Watcher) SpeakQuota() map[string]any {
	w.stateMu.Lock()
	enabled := w.speakEnabled
	perGroup := w.speakPerGroupDaily
	globalLimit := w.speakGlobalDaily
	minInterval := w.speakMinIntervalSec
	w.stateMu.Unlock()

	global, _ := w.store.CountActs("speak", "", startOfDay(time.Now()))
	return map[string]any{
		"enabled":         enabled,
		"today":           global,
		"global_daily":    globalLimit,
		"per_group_daily": perGroup,
		"min_interval":    minInterval,
	}
}
