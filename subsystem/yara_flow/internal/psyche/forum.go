package psyche

// forum.go 心灵侧的论坛链路：
//   - BrowseForum：她自己随心意去看，结果写进活跃记录/记忆，不往本地聊天回投；
//   - RecordForumVisit：本地聊天看完论坛后，把「这次看到了什么」补记一份给心灵。
// 两条路共用聊天工具里的同一个 forum.Service，游标只有一份，避免重复读同一批话题。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/forum"
	"YaraFlow/internal/logger"
)

// SetForumReader 注入论坛浏览入口；未配置论坛时为 nil，思考动作里不会出现 forum。
func (w *Watcher) SetForumReader(fn func(ctx context.Context) (*forum.BrowseResult, error)) {
	w.stateMu.Lock()
	w.forumReader = fn
	w.stateMu.Unlock()
}

// SetForumAgent 注入论坛执行智能体；有它时 forum 动作可以看帖、回帖、发帖，
// 不再只是 BrowseForum 的只读浏览。
func (w *Watcher) SetForumAgent(agent *ForumAgent) {
	w.stateMu.Lock()
	w.forumAgent = agent
	w.stateMu.Unlock()
}

// ForumAvailable 心灵活跃时是否可以用论坛动作。
func (w *Watcher) ForumAvailable() bool {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	return w.forumReader != nil || (w.forumAgent != nil && w.forumAgent.Available())
}

// BrowseForum 心灵自己主动去论坛看看。
// 结果只写进她自己的活跃记录与记忆，不向本地聊天注入任何消息。
func (w *Watcher) BrowseForum(ctx context.Context) (*forum.BrowseResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	w.stateMu.Lock()
	reader := w.forumReader
	w.stateMu.Unlock()
	if reader == nil {
		return nil, fmt.Errorf("论坛浏览未配置")
	}

	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return nil, ErrBusy
	}
	w.busy = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.busy = false
		w.mu.Unlock()
	}()

	title := "月华互助论坛"
	if err := w.store.BeginActivity("forum", title, 0); err != nil {
		return nil, err
	}
	w.addThought("activity_start", "去月华互助论坛看看。")

	start := time.Now()
	visit, err := reader(ctx)
	if err != nil {
		// 节奏闸门/退避未到不是故障：安静收尾，不写失败实况，免得「刚看过」被记成一次失败。
		var backoff *forum.BrowseBackoffError
		if errors.As(err, &backoff) {
			_ = w.store.FinishActivity("forum", title, backoff.Error(), "")
			w.addThought("activity_done", "这次先不去论坛："+backoff.Error())
			// 把退避错误原样返回：调用方据此区分「这次没去」和「去了但没内容」，
			// 同时仍然不算一次失败（不写失败实况、不置 FY）。
			return nil, err
		}
		_ = w.store.FailActivity(err.Error())
		_, _ = w.insertAct(Act{
			Activity:   "forum",
			Target:     "forum",
			Title:      title,
			OK:         false,
			Error:      err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	summary := visit.Summary(6)
	if strings.TrimSpace(summary) == "" {
		summary = "论坛没有新话题。"
	}
	_ = w.store.FinishActivity("forum", title, summary, "")
	w.addThought("activity_done", "去论坛看了看："+summary)
	// 去了就是一次生活经历：别人的帖子和回复也算轻量的社交/好奇接触。
	// 不在这里结算的话，论坛永远只有支出没有满足，思考时自然没有理由选它。
	w.applyForumSatisfaction()

	payload, _ := json.Marshal(map[string]any{
		"origin":        "psyche",
		"summary":       summary,
		"topics":        len(visit.Topics),
		"own_updates":   len(visit.OwnUpdates),
		"own_topic_ids": ownTopicIDs(visit),
		"since_seq":     visit.SinceSeq,
		"next_seq":      visit.NextSeq,
		"has_more":      visit.HasMore,
	})
	actID, _ := w.insertAct(Act{
		Activity:   "forum",
		Target:     "forum",
		Title:      title,
		Result:     string(payload),
		OK:         true,
		DurationMS: time.Since(start).Milliseconds(),
	})
	go storeActivityEpisode("forum", title, summary, "", time.Now(), activityRef(actID))
	return visit, nil
}

// runForumAgent 执行一次论坛智能体指令，并把结果写成统一的论坛活动记录。
func (w *Watcher) runForumAgent(ctx context.Context, instruction, sourceGroup string) (*ForumResult, error) {
	w.stateMu.Lock()
	agent := w.forumAgent
	w.stateMu.Unlock()
	if agent == nil || !agent.Available() {
		return nil, fmt.Errorf("论坛智能体未配置")
	}
	if strings.TrimSpace(instruction) == "" {
		instruction = defaultForumInstruction
	}
	if err := w.store.BeginActivity("forum", "论坛执行", 0); err != nil {
		return nil, err
	}
	start := time.Now()
	res, err := agent.Run(ctx, instruction)
	if err != nil {
		_ = w.store.FailActivity(err.Error())
		_, _ = w.insertAct(Act{
			Activity:   "forum",
			Target:     "forum",
			Title:      "论坛执行",
			OK:         false,
			Error:      err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	title := "论坛执行"
	if strings.TrimSpace(res.PostedTitle) != "" {
		title = "论坛发帖：" + cleanText(res.PostedTitle, 40)
	} else if strings.TrimSpace(res.RepliedTitle) != "" {
		title = "论坛回帖：" + cleanText(res.RepliedTitle, 40)
	}
	payload, _ := json.Marshal(res)
	_ = w.store.FinishActivity("forum", title, res.Answer, "")
	actID, _ := w.insertAct(Act{
		Activity:   "forum",
		Target:     "forum",
		Title:      title,
		Result:     string(payload),
		OK:         true,
		Tokens:     res.Tokens,
		DurationMS: time.Since(start).Milliseconds(),
	})
	w.addThought("activity_done", "去论坛："+cleanText(res.Answer, 120))
	go storeActivityEpisode("forum", title, res.Answer, "", time.Now(), activityRef(actID))
	w.enqueueForumShare(res, sourceGroup)
	return res, nil
}

// enqueueForumShare 发帖/回帖成功后，按 A+B 选群分享：
// A = 这次论坛动作的来源群（有上下文）；B = 最近最活跃的群（兜底）。
func (w *Watcher) enqueueForumShare(res *ForumResult, sourceGroup string) {
	if res == nil || (res.PostedTopicID == "" && res.RepliedTopicID == "") {
		return
	}
	w.stateMu.Lock()
	speakOn := w.speakEnabled
	w.stateMu.Unlock()
	if !speakOn {
		return
	}

	target := strings.TrimSpace(sourceGroup)
	if target == "" || strings.HasPrefix(target, "local:") || strings.HasPrefix(target, "private_") || !w.hasRecentGroup(target) {
		if best := w.pickSpeakGroup(time.Now()); best != nil {
			target = best.ID
		}
	}
	if target == "" {
		return
	}

	topicID := res.PostedTopicID
	topic := ""
	if topicID != "" {
		topic = fmt.Sprintf("我刚在论坛发了个帖子《%s》。%s", res.PostedTitle, res.Answer)
		if res.PostedURL != "" {
			topic += "（" + res.PostedURL + "）"
		}
	} else {
		topicID = res.RepliedTopicID
		topic = fmt.Sprintf("我刚在论坛回了《%s》。%s", res.RepliedTitle, res.Answer)
		if res.RepliedURL != "" {
			topic += "（" + res.RepliedURL + "）"
		}
	}
	if strings.TrimSpace(topicID) == "" || strings.TrimSpace(topic) == "" {
		return
	}

	w.enqueueIntent(&Intent{
		Domain:      intentDomainSocial,
		Reason:      "share_forum",
		DedupeKey:   "share:forum:" + topicID,
		DedupeTTL:   6 * time.Hour,
		Priority:    intentPrioritySpeak - 10,
		Depth:       1,
		SourceGroup: target,
		Topic:       topic,
	})
}

// RecordForumVisit 本地聊天发起浏览后，把看到的内容补记给心灵。
// 不设 busy、不改 current activity，避免打断她正在进行的活动；只写一条活跃记录、
// 一条生活记忆和一条念头。origin=local_chat 用于区分来源，防止与心灵自读重复。
func (w *Watcher) RecordForumVisit(ctx context.Context, visit *forum.BrowseResult, origin string) error {
	_ = ctx
	if !w.Enabled() || !visit.HasNews() {
		return nil
	}
	if strings.TrimSpace(origin) == "" {
		origin = "local_chat"
	}
	summary := visit.Summary(6)
	if strings.TrimSpace(summary) == "" {
		summary = "论坛有新话题。"
	}
	title := fmt.Sprintf("论坛新动态（%d 个话题）", len(visit.Topics))

	payload, _ := json.Marshal(map[string]any{
		"origin":        origin,
		"summary":       summary,
		"topics":        len(visit.Topics),
		"own_updates":   len(visit.OwnUpdates),
		"own_topic_ids": ownTopicIDs(visit),
		"since_seq":     visit.SinceSeq,
		"next_seq":      visit.NextSeq,
		"has_more":      visit.HasMore,
	})
	actID, err := w.insertAct(Act{
		Activity: "forum",
		Target:   "forum",
		Title:    title,
		Result:   string(payload),
		OK:       true,
	})
	if err != nil {
		return err
	}
	w.addThought("activity_done", "论坛那边有动静："+summary)
	go storeActivityEpisode("forum", title, summary, "", time.Now(), activityRef(actID))
	logger.Sugar.Debugw("[论坛] 已把本地浏览写进心灵记录", "origin", origin, "topics", len(visit.Topics))
	return nil
}

// RecordForumWrite 本地聊天发帖/回帖/评论成功后补记给心灵。
// 口径与 RecordForumVisit 一致：不设 busy、不打断当前活动，只写一条活跃记录、一条生活记忆和一条念头。
func (w *Watcher) RecordForumWrite(ctx context.Context, origin, action, target, title, summary string) error {
	_ = ctx
	if !w.Enabled() || strings.TrimSpace(summary) == "" {
		return nil
	}
	if strings.TrimSpace(origin) == "" {
		origin = "local_chat"
	}
	action = strings.TrimSpace(action)
	title = strings.TrimSpace(title)
	if title == "" {
		title = "论坛写入"
	}

	payload, _ := json.Marshal(map[string]any{
		"origin":  origin,
		"action":  action,
		"target":  strings.TrimSpace(target),
		"summary": summary,
	})
	actID, err := w.insertAct(Act{
		Activity: "forum",
		Target:   "forum",
		Title:    title,
		Result:   string(payload),
		OK:       true,
	})
	if err != nil {
		return err
	}
	w.addThought("activity_done", summary)
	go storeActivityEpisode("forum", title, summary, "", time.Now(), activityRef(actID))
	logger.Sugar.Debugw("[论坛] 已把本地写入写进心灵记录", "origin", origin, "action", action)
	return nil
}

// ownTopicIDs 把本轮自己帖子的编号单独列出来，便于心灵侧区分「有人回我」和普通新帖。
func ownTopicIDs(visit *forum.BrowseResult) []string {
	if visit == nil || len(visit.OwnUpdates) == 0 {
		return []string{}
	}
	ids := make([]string, 0, len(visit.OwnUpdates))
	for _, topic := range visit.OwnUpdates {
		ids = append(ids, topic.TopicID)
	}
	return ids
}
