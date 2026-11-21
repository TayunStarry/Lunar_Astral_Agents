package psyche

import (
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
)

// 预算与熔断的默认值。配置里没写时用这些，避免一份旧配置把额度当成 0。
const (
	defaultDailyTokenBudget    = 100000
	defaultConsecutiveFailures = 3
	// 用量到 80% 在状态里给个警告（WebUI 展示用）。
	budgetWarnRatio = 0.8
	// 连续失败后的冷却：第 3 次 1 小时，第 4 次 2 小时，之后封顶 4 小时。
	failureBackoffBaseHours = 1
	failureBackoffMaxHours  = 4
	// 今日用量的缓存时间：心跳每 10 秒一跳，没必要每次都查一遍数据库。
	usageCacheTTL = 30
)

// officeTaskBudget 单件办公任务的总 token 上限（含所有续段）。
// 60k 是以前"每段"的量，一件活跑 6 段就是 36 万（#94/#97）；
// 现在整件活共用 20 万，跑不完就留交接停手。
// 20 万是按实跑账定的：写一份 12KB 档案用了 16.5 万、写 3.6KB 说明用了 22 万（老分段逻辑），
// 只读定位在去掉重复读取后约 10-15 万；15 万会卡在差一点的地方。
func (w *Watcher) officeTaskBudget() int {
	n := config.AppConfig.Psyche.OfficeTaskBudget
	if n <= 0 {
		n = 200000
	}
	return n
}

// officeMaxSegments 同一件事最多自动分成几段做。
func (w *Watcher) officeMaxSegments() int {
	n := config.AppConfig.Psyche.OfficeMaxSegments
	if n <= 0 {
		n = 6
	}
	if n > 20 {
		n = 20
	}
	return n
}

// remainingBudget 今天还剩多少额度；负数按 0 算。
func (w *Watcher) remainingBudget() int {
	left := w.dailyBudgetLimit() - w.tokensUsedToday()
	if left < 0 {
		return 0
	}
	return left
}

// dailyBudgetLimit 当前配置的每日 token 上限。
func (w *Watcher) dailyBudgetLimit() int {
	w.stateMu.Lock()
	limit := w.dailyTokenBudget
	w.stateMu.Unlock()
	if limit <= 0 {
		return defaultDailyTokenBudget
	}
	return limit
}

// tokensUsedToday 今天心灵侧已经花掉的 token（带 30 秒缓存，跨天自动重查）。
func (w *Watcher) tokensUsedToday() int {
	now := time.Now()
	day := now.Format("2006-01-02")

	w.usageMu.Lock()
	if w.usageDay == day && w.usageFetchedAt > 0 && now.Unix()-w.usageFetchedAt < usageCacheTTL {
		used := w.usageTokens
		w.usageMu.Unlock()
		return used
	}

	used, err := w.store.TokensSince(startOfDay(now))
	if err != nil {
		logger.Sugar.Warnw("[心灵] 读取今日用量失败，按额度已耗尽处理", "error", err)
		cached := -1
		if w.usageDay == day {
			cached = w.usageTokens
		}
		w.usageMu.Unlock()
		if cached >= 0 {
			return cached
		}
		// 读不到用量时不能当成 0：那等于把预算限制直接放开。
		return w.dailyBudgetLimit()
	}
	w.usageDay = day
	w.usageTokens = used
	w.usageFetchedAt = now.Unix()
	w.usageMu.Unlock()
	return used
}

// budgetDormant 今天的额度是否已经用完。用完只停自主行为，聊天完全不受影响。
func (w *Watcher) budgetDormant() bool {
	return w.tokensUsedToday() >= w.dailyBudgetLimit()
}

// recordUsage 记一次心灵侧模型调用的 token。失败只写日志，不打断主流程。
func (w *Watcher) recordUsage(kind string, tokens int) {
	if tokens <= 0 {
		return
	}
	if err := w.store.RecordUsage(kind, tokens); err != nil {
		logger.Sugar.Warnw("[心灵] 记录 token 用量失败", "kind", kind, "error", err)
		return
	}
	// 让下一次读取重新查库，保证预算判断不落后于实际用量。
	w.usageMu.Lock()
	w.usageFetchedAt = 0
	w.usageMu.Unlock()
}

// BudgetJSON 供 WebUI 展示今日用量与熔断状态。
func (w *Watcher) BudgetJSON() map[string]any {
	used := w.tokensUsedToday()
	limit := w.dailyBudgetLimit()
	ratio := 0.0
	if limit > 0 {
		ratio = float64(used) / float64(limit)
	}
	return map[string]any{
		"used":       used,
		"limit":      limit,
		"ratio":      ratio,
		"warn":       ratio >= budgetWarnRatio,
		"dormant":    used >= limit,
		"reset_at":   startOfDay(time.Now()) + 86400,
		"checked_at": time.Now().Unix(),
	}
}

// actionKinds 是思考动作类型与活动日志 activity 的唯一映射来源。
// 失败冷却清单、提示词里的避让清单、活动展示都从这里取，避免三处各写一份漏项。
var actionKinds = []struct {
	Type     string
	Activity string
}{
	{"bilibili", "bilibili"},
	{"music", "music"},
	{"web_search", "web_search"},
	{"web_read", "web"},
	{"task", "file"},
	{"forum", "forum"},
	{"bili_reply", "bilibili_social"},
	{"bili_comment", "bilibili_social"},
}

// actionActivity 把思考动作映射成活动日志里的 activity 名，用来算连续失败。
func actionActivity(actionType string) string {
	for _, k := range actionKinds {
		if k.Type == actionType {
			return k.Activity
		}
	}
	return ""
}

// failureKinds 返回所有参与失败冷却的 activity（去重、固定顺序）。
// blocked map、提示词避让清单和活动标签都只认这一份。
func failureKinds() []string {
	seen := make(map[string]bool, len(actionKinds))
	out := make([]string, 0, len(actionKinds))
	for _, k := range actionKinds {
		if k.Activity == "" || seen[k.Activity] {
			continue
		}
		seen[k.Activity] = true
		out = append(out, k.Activity)
	}
	return out
}

// insertAct 统一写活动记录，并让今日用量缓存失效。
// 活动记录本身可能带 tokens（例如任务分段记账），不能让 30 秒缓存继续返回旧值。
func (w *Watcher) insertAct(a Act) (int64, error) {
	id, err := w.store.InsertAct(a)
	if err == nil {
		w.usageMu.Lock()
		w.usageFetchedAt = 0
		w.usageMu.Unlock()
	}
	return id, err
}

func (w *Watcher) consecutiveFailureLimit() int {
	w.stateMu.Lock()
	n := w.consecutiveFailures
	w.stateMu.Unlock()
	if n <= 0 {
		return defaultConsecutiveFailures
	}
	return n
}

// failureBackoff 连续失败后的冷却时长：达到阈值后 1h / 2h / 4h 封顶。
func failureBackoff(streak, limit int) time.Duration {
	if limit <= 0 {
		limit = defaultConsecutiveFailures
	}
	if streak < limit {
		return 0
	}
	hours := failureBackoffBaseHours << (streak - limit)
	if hours > failureBackoffMaxHours {
		hours = failureBackoffMaxHours
	}
	return time.Duration(hours) * time.Hour
}

// actionBlockedKind 用于失败冷却判断。只读 task 不受“写文件”连续失败的影响：
// 写文件失败后，下一步本来就应该是只读定位；把只读也一起关掉会让她永远没法先诊断。
func actionBlockedKind(a *ThinkAction) string {
	if a != nil && a.Type == "task" && strings.EqualFold(a.Mode, TaskModeRead) {
		return ""
	}
	return actionActivity(a.Type)
}

// deferAutoWatch 把驱动式自主唤醒推到失败冷却结束之后，避免 wake 一触发就撞同一个退避。
// 低频思考仍按自己的间隔进行：冷却只是某类动作不能做，不是禁止思考；提示词会告诉她避开它。
func (w *Watcher) deferAutoWatch(d time.Duration) {
	if d <= 0 {
		return
	}
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	st := w.store.Current()
	next := time.Now().Add(d).Unix()
	if next <= st.NextAutoWatchAt {
		return
	}
	_ = w.store.SaveDrives(st.Energy, st.Boredom, st.Curiosity, st.Social, st.Expression,
		st.LastTick, st.Sleeping, next)
}

// blockedByFailures 某类自主活动是否还在失败冷却里；返回剩余时间。
func (w *Watcher) blockedByFailures(activity string, now time.Time) (time.Duration, bool) {
	if activity == "" {
		return 0, false
	}
	streak, lastFailAt, err := w.store.FailureStreak(activity, 10)
	if err != nil || streak <= 0 || lastFailAt <= 0 {
		return 0, false
	}
	backoff := failureBackoff(streak, w.consecutiveFailureLimit())
	if backoff <= 0 {
		return 0, false
	}
	until := time.Unix(lastFailAt, 0).Add(backoff)
	if now.Before(until) {
		return until.Sub(now), true
	}
	return 0, false
}
