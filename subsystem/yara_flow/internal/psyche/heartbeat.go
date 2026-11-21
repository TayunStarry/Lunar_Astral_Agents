package psyche

import (
	"math/rand"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/clock"
	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
)

// 驱力演化速率（每小时）。参数先固定，后续再考虑放进配置。
// 调参目标：四个驱力各自在 2-4 小时内能自然爬到阈值（0.75）附近，而不是某一个长期钉在 100%、别的长期贴 0。
// 实测 10-29：表达 100%（+0.15/h 跑赢群里 -0.10/h 的满足上限）、好奇 9%（读一次网页 -0.30 要 2.5h 才补回来）。
const (
	driveBoredomRate    = 0.20
	driveCuriosityRate  = 0.20
	driveSocialRate     = 0.16
	driveExpressionRate = 0.08
	energyDrainRate     = 0.08
	energyIdleRate      = 0.04
	energyRestRate      = 0.25
	energySleepRate     = 0.50
	// exhaustedEnergy 精力低于这个值就先休息：生理硬约束，不靠模型自觉。
	exhaustedEnergy = 0.10

	// 群聊在场感：别人说一句话就算一次轻量社交接触。
	// 不按"她有没有开口"算，所以群在聊但她没被触发回复时社交也会缓慢回落。
	presenceSocialPerMsg  = 0.003
	presenceBoredomPerMsg = 0.002
	// 每分钟最多累积 0.01，防止刷屏把社交瞬间清空。
	presenceSocialPerMin = 0.010

	// 每小时最多因为群聊而"满足"的驱力量。
	// 之前只有"每分钟"上限，热闹的群一小时能扣掉 0.6 社交/无聊，
	// 远高于自然增速（社交 +0.22/h、无聊 +0.18/h），结果驱力被永久压在 0，
	// 阈值唤醒和主动开口都不会再触发。改成按小时封顶，活跃群也只是"涨得慢"。
	maxSocialSatisfactionPerHour     = 0.20
	maxBoredomSatisfactionPerHour    = 0.10
	maxExpressionSatisfactionPerHour = 0.10
)

// StartHeartbeat 启动本地心跳。心跳只做零成本状态演化，不调 LLM。
func (w *Watcher) StartHeartbeat(cfg config.PsycheConfig) {
	w.ApplyConfig(cfg)
	w.stateMu.Lock()
	w.heartbeatSec = cfg.HeartbeatSec
	if w.heartbeatSec <= 0 {
		w.heartbeatSec = 10
	}
	interval := time.Duration(w.heartbeatSec) * time.Second
	now := nowUnix()
	autoInterval := int64(w.autoIntervalSec)
	hub := w.clockHub
	dispatcher := w.clockDispatcher
	w.stateMu.Unlock()
	// 启动时重新对齐自主计时：停机期间的“该想了/该自己安排了”不再立刻兑现。
	if err := w.store.ResetAutoTimers(now, now+autoInterval); err != nil {
		logger.Sugar.Warnw("[心灵] 启动时重置自主计时失败", "error", err)
	}
	// 自主行为统一走 Intent 队列；调度器只起一条，重复调用 StartHeartbeat 不会多起。
	w.startIntentLoop()

	// 心跳只走统一时钟。没接时钟或注册失败都直接报错，不再退回自带 ticker：
	// 旧路径一旦保留，排障时永远分不清"这一跳是谁发的"。
	w.heartbeatOnce.Do(func() {
		if hub == nil || dispatcher == nil {
			logger.Sugar.Errorw("[心灵] 未接上统一时钟，心跳不会启动")
			return
		}
		if err := dispatcher.Register(clock.Schedule{
			ID:     "psyche.heartbeat",
			Scope:  "psyche",
			Class:  clock.Business,
			Every:  interval,
			Reason: "heartbeat",
		}); err != nil {
			logger.Sugar.Errorw("[心灵] 心跳注册到统一时钟失败，心跳不会启动", "error", err)
			return
		}
		hub.Subscribe("psyche.heartbeat", func(clock.Tick) {
			// 只投递，不在 clock 的派发 goroutine 里跑 Tick。
			select {
			case w.tickCh <- struct{}{}:
			default:
				// 上一跳还没跑完：和原 ticker 的 1 格缓冲语义一致，丢掉这一跳。
			}
		})
		logger.Sugar.Infow("[心灵] 心跳已交给统一时钟", "interval", interval.String())
	})
}

// ApplyConfig 热更新驱力/触发相关配置；心跳间隔本身在启动时固定，改它需要重启。
func (w *Watcher) ApplyConfig(cfg config.PsycheConfig) {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	w.autoIntervalSec = cfg.AutoWatchIntervalSec
	if w.autoIntervalSec <= 0 {
		w.autoIntervalSec = 1800
	}
	w.driveThreshold = cfg.DriveThreshold
	w.wishAutoAdvance = cfg.WishAutoAdvance
	w.thinkIntervalSec = cfg.ThinkIntervalSec
	if w.thinkIntervalSec <= 0 {
		w.thinkIntervalSec = 2700
	}
	w.thinkMaxPerHour = cfg.ThinkMaxPerHour
	if w.thinkMaxPerHour <= 0 {
		w.thinkMaxPerHour = 3
	}
	w.diaryMinImportance = cfg.DiaryMinImportance
	if w.diaryMinImportance <= 0 {
		w.diaryMinImportance = 4
	}
	w.speakEnabled = cfg.Speak.Enabled
	w.speakPerGroupDaily = cfg.Speak.PerGroupDaily
	if w.speakPerGroupDaily <= 0 {
		w.speakPerGroupDaily = 2
	}
	w.speakGlobalDaily = cfg.Speak.GlobalDaily
	if w.speakGlobalDaily <= 0 {
		w.speakGlobalDaily = 8
	}
	w.speakMinIntervalSec = cfg.Speak.MinIntervalSec
	if w.speakMinIntervalSec <= 0 {
		w.speakMinIntervalSec = 1800
	}
	w.speakExpressionLimit = cfg.Speak.ExpressionThreshold
	if w.speakExpressionLimit <= 0 {
		w.speakExpressionLimit = 0.75
	}
	w.speakMaxLen = cfg.Speak.MaxLen
	if w.speakMaxLen <= 0 {
		w.speakMaxLen = 60
	}
	w.speakMaxEmoji = cfg.Speak.MaxEmoji
	if w.speakMaxEmoji == 0 {
		// 0 视为"没配置"：默认最多 1 个；配置里写 -1 才放开。
		w.speakMaxEmoji = 1
	}
	w.speakRepeatWindow = cfg.Speak.RepeatWindow
	if w.speakRepeatWindow <= 0 {
		w.speakRepeatWindow = 5
	}
	w.speakRepeatThreshold = cfg.Speak.RepeatThreshold
	if w.speakRepeatThreshold <= 0 {
		w.speakRepeatThreshold = 0.25
	}
	w.speakBanned = append([]string(nil), cfg.Speak.BannedPhrases...)
	w.webEnabled = cfg.Web.Enabled
	w.filesEnabled = cfg.Files.Enabled
	w.musicOn = cfg.Music.Enabled
	w.mediaEnabled = cfg.Media.Enabled
	// 0 = 看整段视频；>0 时只看开头这么多秒。
	w.mediaVideoSec = cfg.Media.VideoSeconds
	if w.mediaVideoSec < 0 {
		w.mediaVideoSec = 0
	}
	w.mediaVideoFrames = cfg.Media.VideoFrames
	if w.mediaVideoFrames <= 0 {
		w.mediaVideoFrames = 12
	}
	w.mediaAudioSec = cfg.Media.AudioSeconds
	if w.mediaAudioSec <= 0 {
		w.mediaAudioSec = 60
	}
	w.sleepEnabled = cfg.Sleep.Enabled
	w.sleepStart = cfg.Sleep.Start
	if w.sleepStart == "" {
		w.sleepStart = "23:30"
	}
	w.sleepEnd = cfg.Sleep.End
	if w.sleepEnd == "" {
		w.sleepEnd = "07:30"
	}
	w.dailyTokenBudget = cfg.DailyTokenBudget
	if w.dailyTokenBudget <= 0 {
		w.dailyTokenBudget = defaultDailyTokenBudget
	}
	w.consecutiveFailures = cfg.ConsecutiveFailures
	if w.consecutiveFailures <= 0 {
		w.consecutiveFailures = defaultConsecutiveFailures
	}
	w.client.SetAccount(cfg.Bilibili.Account)
	w.biliSubtitles = cfg.Bilibili.Subtitles
	w.learnNotes = cfg.Bilibili.LearnNotes
	w.biliSocialEnabled = cfg.Bilibili.Social.Enabled
	w.biliPollMinSec = cfg.Bilibili.Social.PollMinSec
	w.biliPollMaxSec = cfg.Bilibili.Social.PollMaxSec
	if w.biliPollMinSec < 60 {
		w.biliPollMinSec = defaultBiliPollSec
	}
	if w.biliPollMaxSec < w.biliPollMinSec {
		w.biliPollMaxSec = w.biliPollMinSec + 60
	}
	w.biliRequireApproval = cfg.Bilibili.Social.RequireApproval
	w.biliTestMode = cfg.Bilibili.Social.TestMode
	w.biliTopLevelComment = cfg.Bilibili.Social.TopLevelComment
	w.biliMinCommentSec = cfg.Bilibili.Social.MinCommentInterval
	if w.biliMinCommentSec <= 0 {
		w.biliMinCommentSec = 300
	}
	w.biliMentionWhitelist = append([]config.PsycheBiliMentionTarget(nil), cfg.Bilibili.Social.MentionWhitelist...)
}

// Tick 用当前时间推进一步。
func (w *Watcher) Tick() { w.TickAt(time.Now()) }

// TickAt 可注入时间，供测试使用。
func (w *Watcher) TickAt(now time.Time) {
	enabled := w.store.Current().Enabled
	// 今日 token 额度用完：只停自主行为（思考/日记/自我卡/主动发言/活动都停），聊天完全不受影响。
	// 预算判断要在拿 stateMu 之前做，否则 dailyBudgetLimit 会自己再拿一次锁。
	dormant := false
	if enabled {
		dormant = w.budgetDormant()
		if dormant && now.Unix()-w.lastDormantLogAt >= 3600 {
			w.lastDormantLogAt = now.Unix()
			logger.Sugar.Infow("[心灵] 今天的 token 额度用完了，先不折腾，等明天重置",
				"used", w.tokensUsedToday(), "limit", w.dailyBudgetLimit())
		}
	}

	var thinkDue, diaryDueNow, selfDueNow, speakDueNow bool
	autoIdle := false
	w.stateMu.Lock()
	defer func() {
		w.stateMu.Unlock()
		switch {
		case thinkDue:
			go w.thinkAsync()
		case diaryDueNow:
			go w.diaryAsync()
		case selfDueNow:
			go w.selfAsync()
		case speakDueNow:
			// 主动发言也走收件箱：让调度器统一判断忙/睡眠/预算，
			// 不再和看片、办公续做各判断一遍。
			w.enqueueIntent(&Intent{
				Domain:    intentDomainSocial,
				Reason:    "speak",
				DedupeKey: "social:speak",
				DedupeTTL: speakIntentDedupeTTL,
				Priority:  intentPrioritySpeak,
			})
		}
		// 谁也没找她、她也没在想事：愿望推进器按轮次限速开下一轮。
		// 不扫任务表、不做相似度/冷却判断；人类委托的办公任务优先。
		if autoIdle {
			w.driveWishRound(time.Now())
		}
	}()

	// 快照必须在同一把锁里取：锁外拿到的 st 可能已经被刚落的驱力/活动覆盖，
	// 再 SaveDrives 写回去会把别人的更新冲掉。
	st := w.store.Current()
	if !st.Enabled {
		return
	}
	// 待看列表不能无限变长：一小时检查一次，把 7 天没动的标成过期。
	// 同步执行：只是一次小 UPDATE，放在这里比另起 goroutine 更好保证连接安全。
	if now.Unix()-w.lastStimulusExpire >= 3600 {
		w.lastStimulusExpire = now.Unix()
		if n, err := w.store.ExpireStimuli(7); err == nil && n > 0 {
			logger.Sugar.Infow("[心灵] 过期待看已清理", "count", n)
		}
		// 待确认操作 24 小时没处理就自动过期，避免攒一堆没人管的旧请求。
		if n, err := w.store.ExpirePendingOps(24 * 3600); err == nil && n > 0 {
			logger.Sugar.Infow("[心灵] 超时未确认的操作已过期", "count", n)
		}
	}
	if st.LastTick <= 0 {
		_ = w.store.SaveDrives(st.Energy, st.Boredom, st.Curiosity, st.Social, st.Expression, now.Unix(), st.Sleeping, st.NextAutoWatchAt)
		return
	}

	dt := float64(now.Unix()-st.LastTick) / 3600
	if dt <= 0 {
		return
	}
	// 离线/长时间卡顿最多补 4 小时，避免一觉醒来驱力全满。
	if dt > 4 {
		dt = 4
	}

	sleeping := w.sleepEnabled && inSleepWindow(now, w.sleepStart, w.sleepEnd)
	energy, boredom, curiosity, social, expression :=
		st.Energy, st.Boredom, st.Curiosity, st.Social, st.Expression

	if sleeping {
		energy += energySleepRate * dt
	} else {
		// 正在做事才消耗体力；闲着发呆会慢慢缓一点，
		// 否则"精力 0 → 只能等下一次思考选休息"会卡死。
		if st.ActivityKind != "" || w.isBusy() {
			energy -= energyDrainRate * dt
		} else {
			energy += energyIdleRate * dt
		}
		bf, cf, sf, ef := driveFactors(now.Hour())
		boredom += driveBoredomRate * dt * bf
		curiosity += driveCuriosityRate * dt * cf
		social += driveSocialRate * dt * sf
		expression += driveExpressionRate * dt * ef
	}

	energy = clamp01(energy)
	boredom = clamp01(boredom)
	curiosity = clamp01(curiosity)
	social = clamp01(social)
	expression = clamp01(expression)

	// 把这段时间里"群里有别人说话"的在场感一起结算掉。
	if !sleeping && (w.presenceSocial > 0 || w.presenceBoredom > 0) {
		social = clamp01(social - w.presenceSocial)
		boredom = clamp01(boredom - w.presenceBoredom)
		w.presenceSocial = 0
		w.presenceBoredom = 0
	}

	if sleeping && !st.Sleeping {
		w.addThought("sleep", "困了，先歇会儿。")
	}
	if !sleeping && st.Sleeping {
		w.addThought("wake", "醒了，看看今天干点啥。")
	}

	// 驱力到阈值只是"该想一想了"的提醒，不再直接触发某个固定活动；
	// 要不要看 B 站/上网/什么都不做，由这一次思考的 action 自己决定。
	nextAuto := st.NextAutoWatchAt
	wake := false
	// 论坛也算一种可执行的生活动作；否则只有轮询思考时才看得见它，
	// 驱力到阈值唤醒的那条路永远不会把她带到论坛。
	actionCaps := st.AutoWatch || w.webEnabled || w.musicOn || (w.filesEnabled && w.workRunner != nil) || w.forumReader != nil
	if !dormant && !sleeping && actionCaps && st.ActivityKind == "" && now.Unix() >= nextAuto {
		threshold := w.effectiveThreshold()
		if boredom >= threshold || curiosity >= threshold {
			wake = true
			nextAuto = now.Unix() + int64(w.effectiveAutoInterval())
		}
	}

	persist := wake || sleeping != st.Sleeping || now.Unix()-st.UpdatedAt >= 60
	if persist {
		_ = w.store.SaveDrives(energy, boredom, curiosity, social, expression, now.Unix(), sleeping, nextAuto)
	} else {
		w.store.UpdateDrivesCache(energy, boredom, curiosity, social, expression, now.Unix(), sleeping)
	}

	// 低频思考：到间隔、或者驱力把她唤醒了，就跑一次思考；由思考决定接下来干嘛。
	if !dormant && !sleeping && st.ActivityKind == "" && w.thinker != nil && !w.isBusy() {
		if wake || (w.thinkIntervalSec > 0 && now.Unix()-st.LastThinkAt >= int64(w.thinkIntervalSec)) {
			thinkDue = true
		}
	}
	trigger := wake

	// 日记：攒够重要度、且这一跳没在思考时，压一篇今天的日记。
	if !dormant && !trigger && !thinkDue && !sleeping && st.ActivityKind == "" && !w.isBusy() {
		diaryDueNow = w.diaryDue(now)
	}

	// 自我卡：每 7 天或新日记 ≥ 7 篇时更新一次。
	if !dormant && !trigger && !thinkDue && !diaryDueNow && !sleeping && st.ActivityKind == "" && !w.isBusy() {
		selfDueNow = w.selfDue(now)
	}

	// 主动发言：表达欲或社交欲涨到阈值才想说话，5 分钟内只尝试一次，配额在 SpeakNow 里再核。
	if !dormant && !trigger && !thinkDue && !diaryDueNow && !selfDueNow && !sleeping && st.ActivityKind == "" && !w.isBusy() {
		if w.speakEnabled && w.speakWanted(st) && now.Unix()-w.lastSpeakAttempt >= 300 {
			w.lastSpeakAttempt = now.Unix()
			speakDueNow = true
		}
	}

	// 这一跳什么都不用做：把"可以自己接着干活"交给锁外判断（候选查询会再拿锁）。
	if !dormant && !trigger && !thinkDue && !diaryDueNow && !selfDueNow && !speakDueNow && !sleeping && st.ActivityKind == "" && !w.isBusy() {
		autoIdle = true
	}
}

func (w *Watcher) isBusy() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.busy
}

// speakWanted 表达欲或社交欲到阈值都想开口。只看表达欲会漏掉"没什么想说的、
// 但就是想找人说句话"这一种动机，而社交欲正好只被群里的说话满足。
func (w *Watcher) speakWanted(st State) bool {
	limit := w.speakExpressionLimit
	return st.Expression >= limit || st.Social >= limit
}

// notePresence 群里有人说话（不是她自己）：先记一笔轻微的社交/无聊满足，
// 等下一次心跳统一结算。这样她"在场旁观"也算社交接触，而不是只有开口才算。
func (w *Watcher) notePresence() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	if !st.Enabled || st.Sleeping {
		return
	}
	now := nowUnix()
	minute := now / 60
	if minute != w.presenceMinute {
		w.presenceMinute = minute
		w.presenceMinuteSocial = 0
	}
	if w.presenceMinuteSocial >= presenceSocialPerMin {
		return
	}
	social := w.takeSocialSatisfaction(now, presenceSocialPerMsg)
	boredom := w.takeBoredomSatisfaction(now, presenceBoredomPerMsg)
	w.presenceSocial += social
	w.presenceBoredom += boredom
	w.presenceMinuteSocial += social
}

// pruneChatGroups 去抖表只保留最近一小时内活跃的群，避免群多时无限增长。
func (w *Watcher) pruneChatGroups(now int64) {
	if len(w.lastChatByGroup) <= 200 {
		return
	}
	for g, ts := range w.lastChatByGroup {
		if now-ts > 3600 {
			delete(w.lastChatByGroup, g)
		}
	}
}

// satisfactionCapped 从每小时额度里取本次实际能扣的量。
// 群聊再热闹，也只能把驱力往下压到"每小时上限"，不会一路压到 0。
func (w *Watcher) satisfactionCapped(now int64, want float64, used *float64, limit float64) float64 {
	hour := now / 3600
	if hour != w.satHour {
		w.satHour = hour
		w.satSocial, w.satBoredom, w.satExpression = 0, 0, 0
	}
	left := limit - *used
	if left <= 0 {
		return 0
	}
	if want > left {
		want = left
	}
	*used += want
	return want
}

func (w *Watcher) takeSocialSatisfaction(now int64, want float64) float64 {
	return w.satisfactionCapped(now, want, &w.satSocial, maxSocialSatisfactionPerHour)
}

func (w *Watcher) takeBoredomSatisfaction(now int64, want float64) float64 {
	return w.satisfactionCapped(now, want, &w.satBoredom, maxBoredomSatisfactionPerHour)
}

func (w *Watcher) takeExpressionSatisfaction(now int64, want float64) float64 {
	return w.satisfactionCapped(now, want, &w.satExpression, maxExpressionSatisfactionPerHour)
}

// bumpCuriosity 群里冒出一个新链接/话题，好奇稍微抬一点。
// 是否真的去看仍由下一次思考决定，而且受唤醒间隔约束，不会一群链接就连续刷。
func (w *Watcher) bumpCuriosity(delta float64) {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	if !st.Enabled || st.Sleeping || delta <= 0 {
		return
	}
	curiosity := clamp01(st.Curiosity + delta)
	_ = w.store.SaveDrives(st.Energy, st.Boredom, curiosity, st.Social, st.Expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// bumpExpression 思考时冒出没说出口的念头：表达欲小幅上升。
func (w *Watcher) bumpExpression(delta float64) {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	if !st.Enabled || st.Sleeping || delta <= 0 {
		return
	}
	expression := clamp01(st.Expression + delta)
	_ = w.store.SaveDrives(st.Energy, st.Boredom, st.Curiosity, st.Social, expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// NoteChatFeedback 群聊里正常回了一句：社交和表达得到满足，无聊略降。
// 之前只有"主动发言"会回落驱力，正常接话完全不影响，导致社交/表达一路涨到顶，
// 群聊越活跃她反而越想说话。
func (w *Watcher) NoteChatFeedback(groupID string, isAtMe bool) {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	if !st.Enabled {
		return
	}
	now := nowUnix()
	// 睡眠窗口里驱力本来冻结，聊天满足不该再往下扣，否则一觉醒来比睡前还低。
	if st.Sleeping {
		return
	}
	groupID = strings.TrimSpace(groupID)
	// 连着回好几条只算一次；按群去抖，避免几个群同时聊天互相吞掉反馈。
	if !isAtMe {
		ref := w.lastChatAt
		if groupID != "" {
			ref = w.lastChatByGroup[groupID]
		}
		if now-ref < 30 {
			return
		}
	}
	w.lastChatAt = now
	if groupID != "" {
		if w.lastChatByGroup == nil {
			w.lastChatByGroup = make(map[string]int64)
		}
		w.lastChatByGroup[groupID] = now
		w.pruneChatGroups(now)
	}

	// 群聊是慢节奏场景：正常接一句的满足量要比原来更实在一点，
	// 否则一小时只接一两句，根本抵不过社交 +0.22/h 的累积。
	socialDrop, expressionDrop, boredomDrop, energyDrop := 0.10, 0.06, 0.04, 0.01
	if isAtMe {
		socialDrop, expressionDrop, boredomDrop, energyDrop = 0.14, 0.12, 0.06, 0.02
	}
	socialDrop = w.takeSocialSatisfaction(now, socialDrop)
	expressionDrop = w.takeExpressionSatisfaction(now, expressionDrop)
	boredomDrop = w.takeBoredomSatisfaction(now, boredomDrop)
	social := clamp01(st.Social - socialDrop)
	expression := clamp01(st.Expression - expressionDrop)
	boredom := clamp01(st.Boredom - boredomDrop)
	energy := clamp01(st.Energy - energyDrop)
	_ = w.store.SaveDrives(energy, boredom, st.Curiosity, social, expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)

	logger.Sugar.Debugw("[心灵] 群聊反馈", "group_id", groupID, "at_me", isAtMe,
		"social", social, "expression", expression, "reason", "reply")
}

// applyRestSatisfaction 她选择"歇一会儿"：恢复精力，无聊略降。
// 之前思考里选 rest 只是写一句念头，精力永远停在 0，之后每次思考都只能继续"瘫着"。
func (w *Watcher) applyRestSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	energy := clamp01(st.Energy + 0.30)
	boredom := clamp01(st.Boredom - 0.05)
	_ = w.store.SaveDrives(energy, boredom, st.Curiosity, st.Social, st.Expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// applyFileSatisfaction 翻完一个文件/压缩包：好奇和无聊明显回落，能量略降。
// 和看片不同，不抬高表达欲——弄懂资料通常不是"想马上说话"的场景。
func (w *Watcher) applyFileSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	curiosity := clamp01(st.Curiosity - 0.12)
	boredom := clamp01(st.Boredom - 0.08)
	energy := clamp01(st.Energy - 0.02)
	_ = w.store.SaveDrives(energy, boredom, curiosity, st.Social, st.Expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// applyForumSatisfaction 逛完论坛：看看别人的近况，无聊和好奇回落一点，
// 旁观大家的帖子也算一次很轻的社交接触。比看片/听歌更轻，不抬高表达欲。
func (w *Watcher) applyForumSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	boredom := clamp01(st.Boredom - 0.08)
	curiosity := clamp01(st.Curiosity - 0.08)
	social := clamp01(st.Social - 0.05)
	energy := clamp01(st.Energy - 0.01)
	_ = w.store.SaveDrives(energy, boredom, curiosity, social, st.Expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// applyMusicSatisfaction 听完一首歌：无聊明显回落，好奇小幅回落，表达欲略升。
// 听歌不消耗太多精力，也不像看片那样"看一次饱几小时"。
func (w *Watcher) applyMusicSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	boredom := clamp01(st.Boredom - 0.12)
	curiosity := clamp01(st.Curiosity - 0.06)
	expression := clamp01(st.Expression + 0.06)
	energy := clamp01(st.Energy - 0.02)
	_ = w.store.SaveDrives(energy, boredom, curiosity, st.Social, expression,
		st.LastTick, st.Sleeping, st.NextAutoWatchAt)
}

// applyWatchSatisfaction 看完后回落无聊/好奇，抬高一点表达欲，并推迟下一次自主观看。
// 由 Watch 成功结束后调用，手动触发和自主触发都会走。
func (w *Watcher) applyWatchSatisfaction() {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()

	st := w.store.Current()
	boredom := clamp01(st.Boredom - 0.15)
	curiosity := clamp01(st.Curiosity - 0.18)
	expression := clamp01(st.Expression + 0.10)
	energy := clamp01(st.Energy - 0.03)

	next := time.Now().Unix() + int64(w.effectiveAutoInterval())
	if next > 0 {
		next += rand.Int63n(600) // 0~10 分钟抖动
	}
	_ = w.store.SaveDrives(energy, boredom, curiosity, st.Social, expression, st.LastTick, st.Sleeping, next)
}

func (w *Watcher) effectiveAutoInterval() int {
	if w.autoIntervalSec > 0 {
		return w.autoIntervalSec
	}
	return 1800
}

func (w *Watcher) effectiveThreshold() float64 {
	if w.driveThreshold > 0 {
		return w.driveThreshold
	}
	return 0.75
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// driveFactors 时段系数：不同时间对无聊/好奇/社交/表达的推动不一样。
func driveFactors(hour int) (boredom, curiosity, social, expression float64) {
	switch {
	case hour >= 6 && hour < 12:
		return 1.0, 1.2, 0.9, 0.9
	case hour >= 12 && hour < 18:
		return 1.1, 1.0, 1.1, 1.0
	case hour >= 18 && hour < 23:
		return 1.2, 0.9, 1.2, 1.2
	default:
		return 0.8, 0.8, 0.8, 0.8
	}
}

// inSleepWindow 判断是否处于睡眠窗口，支持跨午夜（23:30-07:30）。
func inSleepWindow(now time.Time, start, end string) bool {
	sh, sm := parseHHMM(start, 23, 30)
	eh, em := parseHHMM(end, 7, 30)
	cur := now.Hour()*60 + now.Minute()
	s := sh*60 + sm
	e := eh*60 + em
	if s == e {
		return false
	}
	if s < e {
		return cur >= s && cur < e
	}
	return cur >= s || cur < e
}

func parseHHMM(s string, defH, defM int) (int, int) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return defH, defM
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return defH, defM
	}
	return h, m
}
