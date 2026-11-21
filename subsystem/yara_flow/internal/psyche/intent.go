package psyche

// intent.go 自主行为的统一收件箱：触发源只投递 Intent，调度器决定什么时候、交给哪个域执行。
//
// 现在"什么时候做、能不能做"散在 heartbeat、ThinkNow、办公续做、愿望推进、主动发言里，
// 每处各判断一遍忙/睡眠/预算；这里把它们收成一条串行流水线：
//
//	触发源 → Intent 队列（去重/优先级） → 调度器（忙/睡眠/预算/能力） → 域执行 → 统一结果卡
//
// 域本身不感知调度：life/forum 仍走 executeThinkActionWith，work 仍走 ResumeTask/愿望推进，
// social 仍走 SpeakNow。这样加新域时不用改心跳和思考的触发逻辑。

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/clock"
	"YaraFlow/internal/logger"
)

// 域：按"谁真正干活"划分，不按产品功能划分。
const (
	intentDomainLife   = "life"
	intentDomainWork   = "work"
	intentDomainSocial = "social"
	intentDomainForum  = "forum"
)

// 优先级：数值越大越先跑。同一优先级按创建时间先到先跑。
const (
	intentPriorityWorkContinue = 80
	intentPriorityWishAdvance  = 70
	intentPrioritySpeak        = 60
	intentPriorityAction       = 50
	intentPriorityForum        = 40
	intentPriorityRandom       = 30
)

const (
	defaultIntentDedupeTTL = 10 * time.Minute
	forumIntentDedupeTTL   = 15 * time.Minute
	speakIntentDedupeTTL   = 5 * time.Minute
	// 收件箱硬上限：正常触发量远低于这个数；真堆满时淘汰优先级最低的旧申请。
	defaultIntentQueueCap = 64
	// 跨域链最多允许几层：life→social 是 1 层；超过就停，防止将来域之间互相追加入队形成死循环。
	maxIntentDepth = 3
)

// Intent 一条"想做某类事"的申请，不是任务本身。
// Action 是给 life/forum 域的动作；TaskID/WishID 是给 work 域的指针。
type Intent struct {
	ID        int64         `json:"id"`
	Domain    string        `json:"domain"`
	Reason    string        `json:"reason"`
	DedupeKey string        `json:"dedupe_key,omitempty"`
	DedupeTTL time.Duration `json:"-"`
	MaxAge    time.Duration `json:"-"`
	Priority  int           `json:"priority"`
	// Depth 这条申请是第几层跨域链：0 = 触发源直接产生，1 = 域执行后再派生。
	Depth  int          `json:"depth"`
	Action *ThinkAction `json:"action,omitempty"`
	TaskID int64        `json:"task_id,omitempty"`
	WishID int64        `json:"wish_id,omitempty"`
	// SourceGroup 只用于本地聊天触发的办公结果回投；普通生活动作不需要。
	SourceGroup string `json:"source_group,omitempty"`
	// ShareGroup 非空时，life 动作成功后可以在该群补一句；只有群里的链接派生的动作才会填。
	ShareGroup string `json:"share_group,omitempty"`
	// Topic 给 social 域的分享主题（例如刚看完的视频摘要）。
	Topic string `json:"topic,omitempty"`
	// OnSuccess 只在动作真的执行成功后调用，用来提交愿望进度。
	OnSuccess func()    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

func (it *Intent) dedupeTTL() time.Duration {
	if it == nil {
		return 0
	}
	if it.DedupeTTL > 0 {
		return it.DedupeTTL
	}
	return defaultIntentDedupeTTL
}

// maxAge 一条申请最多等多久；过了就代表"当时的念头已经过去了"，不再执行。
func (it *Intent) maxAge() time.Duration {
	if it == nil {
		return 0
	}
	if it.MaxAge > 0 {
		return it.MaxAge
	}
	switch it.Domain {
	case intentDomainWork:
		// 办公续做/愿望推进可以等，但也不能拿两小时前的工单直接开工。
		return 2 * time.Hour
	case intentDomainSocial:
		// 主动发言最怕过时：十五分钟前的"想说话"现在说会很怪。
		return 15 * time.Minute
	default:
		return 30 * time.Minute
	}
}

// IntentResult 统一结果卡：不管哪个域干完，都写同一种回执。
type IntentResult struct {
	IntentID   int64     `json:"intent_id"`
	Domain     string    `json:"domain"`
	Reason     string    `json:"reason"`
	OK         bool      `json:"ok"`
	Blocked    string    `json:"blocked,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	At         time.Time `json:"at"`
}

// IntentQueue 内存收件箱：按优先级排序，按 DedupeKey 合并短时间内的重复申请。
// 只由调度器单 goroutine 消费；Push/Requeue 可以来自心跳、思考、聊天观察者。
type IntentQueue struct {
	mu       sync.Mutex
	items    []*Intent
	seen     map[string]time.Time
	seq      int64
	capacity int
}

func NewIntentQueue() *IntentQueue {
	return &IntentQueue{seen: make(map[string]time.Time), capacity: defaultIntentQueueCap}
}

func (q *IntentQueue) limit() int {
	if q.capacity <= 0 {
		return defaultIntentQueueCap
	}
	return q.capacity
}

// Push 投递一条申请；同一 DedupeKey 在 TTL 内已投递过、或还在队列里时返回 false。
func (q *IntentQueue) Push(it *Intent) bool {
	if it == nil {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	now := time.Now()
	q.pruneLocked(now)
	key := strings.TrimSpace(it.DedupeKey)
	if key != "" {
		if at, ok := q.seen[key]; ok && now.Sub(at) < it.dedupeTTL() {
			return false
		}
		for _, existing := range q.items {
			if existing.DedupeKey == key {
				return false
			}
		}
	}
	// 硬上限：真堆满时只留优先级更高的；同优先级保留更早的申请。
	if len(q.items) >= q.limit() {
		lowest := 0
		for i := 1; i < len(q.items); i++ {
			if q.items[i].Priority < q.items[lowest].Priority ||
				(q.items[i].Priority == q.items[lowest].Priority && q.items[i].CreatedAt.Before(q.items[lowest].CreatedAt)) {
				lowest = i
			}
		}
		if it.Priority <= q.items[lowest].Priority {
			logger.Sugar.Debugw("[调度] 收件箱已满，丢弃低优先级新意图",
				"domain", it.Domain, "reason", it.Reason, "priority", it.Priority)
			return false
		}
		dropped := q.items[lowest]
		q.items = append(q.items[:lowest], q.items[lowest+1:]...)
		logger.Sugar.Infow("[调度] 收件箱已满，淘汰最低优先级",
			"dropped_id", dropped.ID, "dropped_domain", dropped.Domain, "dropped_reason", dropped.Reason)
	}
	if key != "" {
		q.seen[key] = now
	}
	q.pushLocked(it, now, true)
	return true
}

// Requeue 把本轮暂时跑不了的申请放回队列；不重新参与去重，也不刷新 TTL。
func (q *IntentQueue) Requeue(it *Intent) {
	if it == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	// 保持原 ID：同一条意图在日志和结果卡里始终是同一个编号。
	q.pushLocked(it, time.Now(), false)
}

func (q *IntentQueue) pushLocked(it *Intent, now time.Time, newID bool) {
	if newID || it.ID == 0 {
		q.seq++
		it.ID = q.seq
	}
	if it.CreatedAt.IsZero() {
		it.CreatedAt = now
	}
	q.items = append(q.items, it)
	sort.SliceStable(q.items, func(i, j int) bool {
		if q.items[i].Priority != q.items[j].Priority {
			return q.items[i].Priority > q.items[j].Priority
		}
		return q.items[i].CreatedAt.Before(q.items[j].CreatedAt)
	})
}

// Pop 取优先级最高的一条；空队列返回 nil。
func (q *IntentQueue) Pop() *Intent {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	it := q.items[0]
	q.items = q.items[1:]
	return it
}

func (q *IntentQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// HasPending 判断某个去重键是否还在队列里；用于"下一跳别重复安排同一件事"。
func (q *IntentQueue) HasPending(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, it := range q.items {
		if it.DedupeKey == key {
			return true
		}
	}
	return false
}

// Snapshot 返回队列副本，供测试和排障用。
func (q *IntentQueue) Snapshot() []Intent {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Intent, 0, len(q.items))
	for _, it := range q.items {
		out = append(out, *it)
	}
	return out
}

func (q *IntentQueue) pruneLocked(now time.Time) {
	for key, at := range q.seen {
		if now.Sub(at) > time.Hour {
			delete(q.seen, key)
		}
	}
}

// ensureIntentQueue 懒初始化，测试里直接构造 Watcher 也能用。
func (w *Watcher) ensureIntentQueue() *IntentQueue {
	w.intentQueueOnce.Do(func() {
		if w.intentQueue == nil {
			w.intentQueue = NewIntentQueue()
		}
		if w.intentWake == nil {
			w.intentWake = make(chan struct{}, 1)
		}
	})
	return w.intentQueue
}

// enqueueIntent 投递一条申请并唤醒调度器；重复申请返回 false。
func (w *Watcher) enqueueIntent(it *Intent) bool {
	if it == nil {
		return false
	}
	if !w.ensureIntentQueue().Push(it) {
		logger.Sugar.Debugw("[调度] 重复意图已合并", "domain", it.Domain, "reason", it.Reason, "key", it.DedupeKey)
		return false
	}
	select {
	case w.intentWake <- struct{}{}:
	default:
	}
	logger.Sugar.Debugw("[调度] 收到意图", "id", it.ID, "domain", it.Domain, "reason", it.Reason, "priority", it.Priority)
	return true
}

// startIntentLoop 启动唯一的调度 goroutine；重复调用无副作用。
//
// 30 秒兜底完全由统一时钟发 tick；没有第二条 ticker。
func (w *Watcher) startIntentLoop() {
	w.ensureIntentQueue()

	w.intentLoopOnce.Do(func() {
		w.stateMu.Lock()
		hub, disp := w.clockHub, w.clockDispatcher
		w.stateMu.Unlock()

		// 循环只等邮箱：手动投递的意图也要靠它消费，所以无论有没有时钟都要起。
		go w.intentLoop()

		if hub == nil || disp == nil {
			logger.Sugar.Errorw("[调度] 未接上统一时钟，30 秒意图兜底不会触发")
			return
		}
		if err := disp.Register(clock.Schedule{
			ID:     "psyche.intent",
			Scope:  "psyche",
			Class:  clock.Business,
			Every:  30 * time.Second,
			Reason: "intent",
		}); err != nil {
			logger.Sugar.Errorw("[调度] 意图兜底注册到统一时钟失败", "error", err)
			return
		}
		hub.Subscribe("psyche.intent", func(clock.Tick) {
			select {
			case w.intentWake <- struct{}{}:
			default:
			}
		})
	})
}

func (w *Watcher) intentLoop() {
	for range w.intentWake {
		w.drainIntents()
	}
}

// drainIntents 串行消费队列；遇到忙/睡眠这类临时状态就放回去，等下一跳。
func (w *Watcher) drainIntents() {
	q := w.ensureIntentQueue()
	for {
		it := q.Pop()
		if it == nil {
			return
		}
		// 跨域链太深：前面的域已经派生过几层，再追下去容易变成死循环。
		if it.Depth > maxIntentDepth {
			reason := "这件事已经连着派了好几层，先停一下，别再往下追。"
			w.noteDroppedIntent(it, reason)
			w.recordIntentResult(IntentResult{
				IntentID: it.ID,
				Domain:   it.Domain,
				Reason:   it.Reason,
				Blocked:  reason,
				At:       time.Now(),
			})
			continue
		}
		// 当时的念头已经过去：宁可这一次不做，也不拿半小时前的想法硬执行。
		if !it.CreatedAt.IsZero() {
			if age := time.Since(it.CreatedAt); age > it.maxAge() {
				reason := "刚才想做的事已经过时了，这次不硬做。"
				w.noteDroppedIntent(it, reason)
				w.recordIntentResult(IntentResult{
					IntentID: it.ID,
					Domain:   it.Domain,
					Reason:   it.Reason,
					Blocked:  fmt.Sprintf("%s（等了 %s）", reason, age.Round(time.Minute)),
					At:       time.Now(),
				})
				continue
			}
		}
		reason, transient := w.intentBlocked(it)
		if reason != "" {
			if transient {
				q.Requeue(it)
				logger.Sugar.Debugw("[调度] 先等一等", "id", it.ID, "domain", it.Domain, "reason", reason)
				return
			}
			w.noteDroppedIntent(it, reason)
			w.recordIntentResult(IntentResult{
				IntentID: it.ID,
				Domain:   it.Domain,
				Reason:   it.Reason,
				Blocked:  reason,
				At:       time.Now(),
			})
			continue
		}
		w.recordIntentResult(w.runIntent(it))
	}
}

// noteDroppedIntent 把"想了但没做"写回念头流，下一轮思考不会把它当成已经做过。
// noteActionBlocked 自带 6 小时同因去重，不会因为心跳反复重试而刷屏。
func (w *Watcher) noteDroppedIntent(it *Intent, reason string) {
	if it == nil || !w.Enabled() {
		return
	}
	w.noteActionBlocked(reason)
}

// intentBlocked 判断这条申请现在能不能跑。
// transient=true 表示只是忙/睡，过一会儿还能跑；false 表示能力没开或预算用完，直接丢弃。
func (w *Watcher) intentBlocked(it *Intent) (reason string, transient bool) {
	if it == nil {
		return "空意图", false
	}
	if !w.Enabled() {
		return "心灵已关闭", false
	}
	st := w.store.Current()
	if st.Sleeping {
		return "睡眠中", true
	}
	if st.ActivityKind != "" || w.isBusy() {
		return "正在忙", true
	}
	// 预算只管会花钱的动作；休息不花 token，仍然放行。
	if w.budgetDormant() && (it.Action == nil || it.Action.Type != "rest") {
		return "今日额度用完", false
	}

	caps := w.thinkCaps()
	switch it.Domain {
	case intentDomainForum:
		if !caps.Forum {
			return "论坛能力没开", false
		}
	case intentDomainLife:
		if it.Action == nil {
			return "没有动作", false
		}
		switch it.Action.Type {
		case "bilibili":
			if !caps.Bilibili {
				return "看 B 站的能力没开", false
			}
		case "music":
			if !caps.Music {
				return "听歌的能力没开", false
			}
		case "web_read", "web_search":
			if !caps.Web {
				return "上网的能力没开", false
			}
		}
	case intentDomainWork:
		if !caps.Files {
			return "办公能力没开", false
		}
	case intentDomainSocial:
		w.stateMu.Lock()
		enabled := w.speakEnabled
		w.stateMu.Unlock()
		if !enabled {
			return "主动发言没开", false
		}
	}
	return "", false
}

func (w *Watcher) runIntent(it *Intent) IntentResult {
	start := time.Now()
	res := IntentResult{
		IntentID: it.ID,
		Domain:   it.Domain,
		Reason:   it.Reason,
		At:       start,
	}

	switch it.Domain {
	case intentDomainLife:
		if it.Action == nil {
			res.Blocked = "没有动作"
			break
		}
		res.Blocked, res.OK = w.executeThinkActionWithResult(it.Action, false, it.SourceGroup, it.OnSuccess)
		if res.OK {
			res.Summary = actionSummary(it.Action)
			// 这条动作来自群里的链接：看完再排一条 social 意图，回原群自然接一句。
			// 配额、间隔、睡眠仍由 SpeakNow 统一把关；这里只负责把两件事串起来。
			if it.ShareGroup != "" {
				w.enqueueShareIntent(it)
			}
		}

	case intentDomainForum:
		if it.Action == nil {
			res.Blocked = "没有动作"
			break
		}
		w.stateMu.Lock()
		agent := w.forumAgent
		w.stateMu.Unlock()
		if agent != nil && agent.Available() {
			instruction := strings.TrimSpace(it.Action.Query)
			if instruction == "" {
				instruction = strings.TrimSpace(it.Action.Target)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
			forumRes, err := w.runForumAgent(ctx, instruction, it.SourceGroup)
			cancel()
			if err != nil {
				res.Blocked = err.Error()
			} else {
				res.OK = true
				res.Summary = forumRes.Answer
			}
		} else {
			// 没有论坛智能体时退回只读浏览；至少还能看看新话题。
			res.Blocked, res.OK = w.executeThinkActionWithResult(it.Action, false, it.SourceGroup, it.OnSuccess)
			if res.OK {
				res.Summary = actionSummary(it.Action)
			}
		}

	case intentDomainWork:
		switch {
		case it.TaskID > 0:
			if err := w.ResumeTask(it.TaskID); err != nil {
				res.Blocked = err.Error()
			} else {
				res.OK = true
				res.Summary = fmt.Sprintf("继续任务 #%d", it.TaskID)
			}
		case it.WishID > 0:
			wv, err := w.store.WishByID(it.WishID)
			if err != nil || wv == nil {
				res.Blocked = "愿望不存在或已删除"
				break
			}
			if id, err := w.enqueueWishAdvance(wv); err != nil {
				res.Blocked = err.Error()
				w.noteWishAdvanceFail(wv.ID)
			} else {
				res.OK = true
				res.Summary = fmt.Sprintf("推进愿望 #%d → 任务 #%d", it.WishID, id)
			}
		default:
			res.Blocked = "工作意图没有任务或愿望"
		}

	case intentDomainSocial:
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		var (
			speakRes *SpeakResult
			err      error
		)
		if strings.TrimSpace(it.Topic) != "" {
			// 看完群里的视频/网页后回来接一句：指定群，带上刚看到的内容。
			speakRes, err = w.SpeakAbout(ctx, it.SourceGroup, it.Topic, false)
		} else {
			speakRes, err = w.SpeakNow(ctx, "", false)
		}
		switch {
		case err != nil:
			res.Blocked = err.Error()
		case speakRes == nil:
			// SpeakNow 在配额/间隔/没有合适群时返回 nil,nil，这不是失败，只是这次没说。
			res.Blocked = "这次没有合适的场合或配额"
		default:
			res.OK = true
			if name := strings.TrimSpace(speakRes.GroupName); name != "" {
				res.Summary = "在「" + name + "」说了一句"
			} else {
				res.Summary = "主动说了一句"
			}
		}
	}

	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

// enqueueShareIntent 看完群里的链接后，排一条"回原群接一句"的 social 意图。
// 只在 life 动作成功、且确实来自群里的待看链接时调用；配额和间隔由 SpeakAbout 再核。
func (w *Watcher) enqueueShareIntent(it *Intent) {
	if it == nil || it.Action == nil || it.ShareGroup == "" {
		return
	}
	st := w.store.Current()
	title := strings.TrimSpace(st.RecentTitle)
	if title == "" {
		title = strings.TrimSpace(it.Action.Target)
	}
	if title == "" {
		return
	}
	topic := "刚看了《" + title + "》"
	if summary := strings.TrimSpace(st.RecentSummary); summary != "" {
		topic += "：" + truncateRunes(summary, 160)
	}
	if note := strings.TrimSpace(st.RecentNote); note != "" {
		topic += "；感受：" + truncateRunes(note, 60)
	}

	key := "share:" + it.ShareGroup
	if target := strings.TrimSpace(it.Action.Target); target != "" {
		key += ":" + strings.ToLower(target)
	}
	if w.enqueueIntent(&Intent{
		Domain:      intentDomainSocial,
		Reason:      "share_video",
		DedupeKey:   key,
		DedupeTTL:   2 * time.Hour,
		Priority:    intentPrioritySpeak - 10,
		Depth:       it.Depth + 1,
		SourceGroup: it.ShareGroup,
		Topic:       topic,
	}) {
		logger.Sugar.Infow("[调度] 看完群里的视频，准备回群接一句", "group", it.ShareGroup, "title", title)
	}
}

func (w *Watcher) recordIntentResult(res IntentResult) {
	w.intentMu.Lock()
	w.intentResults = append(w.intentResults, res)
	if len(w.intentResults) > 50 {
		w.intentResults = w.intentResults[len(w.intentResults)-50:]
	}
	w.intentMu.Unlock()

	if res.OK {
		logger.Sugar.Infow("[调度] 意图完成", "id", res.IntentID, "domain", res.Domain,
			"reason", res.Reason, "summary", res.Summary, "ms", res.DurationMS)
		return
	}
	logger.Sugar.Debugw("[调度] 意图没跑成", "id", res.IntentID, "domain", res.Domain,
		"reason", res.Reason, "blocked", res.Blocked)
}

// IntentSnapshot 当前队列副本，供测试/排障。
func (w *Watcher) IntentSnapshot() []Intent {
	return w.ensureIntentQueue().Snapshot()
}

// hasPendingIntent 去重键是否已经在队列里等着跑。
func (w *Watcher) hasPendingIntent(key string) bool {
	return w.ensureIntentQueue().HasPending(key)
}

// IntentResults 最近 50 条结果卡副本，供测试/排障。
func (w *Watcher) IntentResults() []IntentResult {
	w.intentMu.Lock()
	defer w.intentMu.Unlock()
	out := make([]IntentResult, len(w.intentResults))
	copy(out, w.intentResults)
	return out
}

// dispatchContext 给 Think 一小段"上一轮成没成、现在有什么在排队"，
// 让她知道自己刚才做的事有没有落地，也避免重复提已经在队列里的事。
func (w *Watcher) dispatchContext() string {
	var lines []string
	results := w.IntentResults()
	if len(results) > 0 {
		last := results[len(results)-1]
		status := "成功"
		if !last.OK {
			status = "没成"
			if blocked := strings.TrimSpace(last.Blocked); blocked != "" {
				status += "：" + blocked
			}
		}
		summary := strings.TrimSpace(last.Summary)
		if summary == "" {
			summary = strings.TrimSpace(last.Reason)
		}
		lines = append(lines, fmt.Sprintf("上一轮调度：%s %s（%s）", last.Domain, summary, status))
	} else {
		lines = append(lines, "上一轮调度：没有待执行的调度。")
	}

	queue := w.IntentSnapshot()
	if len(queue) == 0 {
		lines = append(lines, "正在排队：空。")
	} else {
		var qs []string
		for i, it := range queue {
			if i >= 3 {
				break
			}
			label := it.Domain
			if it.Action != nil {
				label += "/" + it.Action.Type
			}
			qs = append(qs, fmt.Sprintf("%s（priority %d）", label, it.Priority))
		}
		lines = append(lines, "正在排队："+strings.Join(qs, "；"))
	}
	return strings.Join(lines, "\n")
}

// intentForAction 把一次思考选出的动作翻译成 life/forum 域的申请。
func (w *Watcher) intentForAction(a *ThinkAction, sourceGroup string, onSuccess func()) *Intent {
	if a == nil {
		return nil
	}
	domain := intentDomainLife
	priority := intentPriorityAction
	ttl := defaultIntentDedupeTTL
	switch a.Type {
	case "forum":
		domain = intentDomainForum
		priority = intentPriorityForum
		ttl = forumIntentDedupeTTL
	case "web_read", "web_search":
		priority = intentPriorityAction - 5
	case "bilibili", "music":
		if a.Mode == "random" || a.Mode == "recommended" {
			priority = intentPriorityRandom
		}
	}
	it := &Intent{
		Domain:      domain,
		Reason:      "think:" + a.Type,
		DedupeKey:   actionDedupeKey(a),
		DedupeTTL:   ttl,
		Priority:    priority,
		Action:      a,
		SourceGroup: sourceGroup,
		OnSuccess:   onSuccess,
	}
	// 群里有人发来的视频：看完成功后可以回原群自然接一句。
	// 随机刷/愿望里的视频不填，避免她到处广播"我刚看了什么"。
	if a.Type == "bilibili" && a.Mode == "specified" {
		if s := w.stimulusForAction(a); s != nil && strings.TrimSpace(s.GroupID) != "" {
			it.ShareGroup = strings.TrimSpace(s.GroupID)
		}
	}
	return it
}

// stimulusForAction 找到这次动作对应的待看链接；没有就返回 nil。
func (w *Watcher) stimulusForAction(a *ThinkAction) *Stimulus {
	if a == nil || strings.TrimSpace(a.Target) == "" {
		return nil
	}
	list, err := w.store.Stimuli("pending", 5)
	if err != nil {
		return nil
	}
	return matchStimulus(list, a.Target)
}

// actionDedupeKey 把"同一件事"归一成一个键，避免同一轮想法被反复排队。
func actionDedupeKey(a *ThinkAction) string {
	if a == nil {
		return ""
	}
	switch a.Type {
	case "bilibili":
		if a.Mode == "specified" && strings.TrimSpace(a.Target) != "" {
			return "bilibili:target:" + strings.ToLower(strings.TrimSpace(a.Target))
		}
		if q := strings.TrimSpace(a.Query); q != "" {
			return "bilibili:search:" + q
		}
		return "bilibili:random"
	case "music":
		if t := strings.TrimSpace(a.Target); t != "" {
			return "music:target:" + strings.ToLower(t)
		}
		if q := strings.TrimSpace(a.Query); q != "" {
			return "music:search:" + q
		}
		return "music:random"
	case "web_read":
		return "web:" + strings.ToLower(strings.TrimSpace(a.Target))
	case "web_search":
		if q := strings.TrimSpace(a.Query); q != "" {
			return "web_search:" + q
		}
		return "web_search"
	case "forum":
		return "forum"
	case "rest":
		return "rest"
	default:
		return a.Type
	}
}

func actionSummary(a *ThinkAction) string {
	if a == nil {
		return ""
	}
	switch a.Type {
	case "bilibili":
		if t := strings.TrimSpace(a.Target); t != "" {
			return "看了《" + t + "》"
		}
		return "看了一个视频"
	case "music":
		if t := strings.TrimSpace(a.Target); t != "" {
			return "听了《" + t + "》"
		}
		return "听了一首歌"
	case "web_read":
		return "读了一个网页"
	case "web_search":
		if q := strings.TrimSpace(a.Query); q != "" {
			return "搜了「" + q + "」"
		}
		return "上网搜了一下"
	case "forum":
		return "去论坛看了看"
	case "rest":
		return "歇了一会儿"
	default:
		return a.Type
	}
}
