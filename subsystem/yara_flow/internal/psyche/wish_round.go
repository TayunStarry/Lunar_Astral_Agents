package psyche

import (
	"fmt"
	"time"

	"YaraFlow/internal/logger"
)

// 愿望是长期目标，不是一口气跑完的批处理：一轮结束后先回到等待，
// 过一段时间、且她真的闲着时，才开下一轮。这是限速，不是内容判断。
const (
	wishRoundInterval = 30 * time.Minute
	wishRoundsPerDay  = 3
	// 同一个原因连续卡住这么多轮，才把这个愿望停下来等人处理。
	wishBlockedAfterRounds = 3
)

// nextWishRoundCandidate 找一个到点可以开下一轮的愿望。
// 只检查状态：active、轮次没满、今天轮数没超、没有正在跑的办公任务、预算还够。
func (w *Watcher) nextWishRoundCandidate(now time.Time) *Wish {
	w.stateMu.Lock()
	on := w.wishAutoAdvance
	w.stateMu.Unlock()
	if !on {
		return nil
	}
	if w.remainingBudget() < minContinueBudget {
		return nil
	}
	// 人类委托的办公任务优先：有排队/运行中的任务就先等它。
	if list, err := w.store.Tasks(TaskQueued, 1); err == nil && len(list) > 0 {
		return nil
	}
	if list, err := w.store.Tasks(TaskRunning, 1); err == nil && len(list) > 0 {
		return nil
	}
	wishes, err := w.store.ActiveWishes(5)
	if err != nil {
		return nil
	}
	for i := range wishes {
		wv := &wishes[i]
		if wv.MaxRounds > 0 && wv.RoundsStarted >= wv.MaxRounds {
			continue
		}
		if wv.LastRoundAt > 0 && now.Sub(time.Unix(wv.LastRoundAt, 0)) < wishRoundInterval {
			continue
		}
		if n, cerr := w.store.CountTasksByWishSince(wv.ID, startOfDay(now)); cerr == nil && n >= wishRoundsPerDay {
			continue
		}
		if active, aerr := w.store.ActiveTaskIDByWish(wv.ID); aerr == nil && active > 0 {
			continue
		}
		if w.hasPendingIntent(fmt.Sprintf("wish:%d", wv.ID)) || w.wishAdvanceFailed(wv.ID) {
			continue
		}
		return wv
	}
	return nil
}

// driveWishRound 是愿望推进的唯一入口：空闲时最多排一轮。
// 只投递一个工作意图，真正的任务入队仍走 enqueueWishAdvance，保持串行。
func (w *Watcher) driveWishRound(now time.Time) {
	w.stateMu.Lock()
	on := w.wishAutoAdvance
	w.stateMu.Unlock()
	if !on {
		return
	}
	// 轮次用完的愿望先明确标成 blocked，别让它挂在 active 里永远等不到下一轮。
	if list, err := w.store.ActiveWishes(20); err == nil {
		for i := range list {
			wv := &list[i]
			if wv.MaxRounds <= 0 || wv.RoundsStarted < wv.MaxRounds {
				continue
			}
			if err := w.store.SetWishBlocked(wv.ID, "轮次用完了，先停一停"); err != nil {
				logger.Sugar.Warnw("[心灵] 愿望轮次用完，标记阻塞失败", "wish", wv.ID, "error", err)
				continue
			}
			logger.Sugar.Infow("[心灵] 愿望轮次用完，先停下", "wish", wv.ID, "rounds", wv.RoundsStarted, "max", wv.MaxRounds)
		}
	}

	wv := w.nextWishRoundCandidate(now)
	if wv == nil {
		return
	}
	if !w.enqueueIntent(&Intent{
		Domain:    intentDomainWork,
		Reason:    "wish_round",
		DedupeKey: fmt.Sprintf("wish:%d", wv.ID),
		DedupeTTL: defaultIntentDedupeTTL,
		Priority:  intentPriorityWishAdvance,
		WishID:    wv.ID,
	}) {
		return
	}
	w.addThought("intent", "按今天的节奏，把「"+cleanText(wv.Title, 24)+"」往前推一轮。")
	logger.Sugar.Infow("[心灵] 愿望到点，推进一轮", "wish", wv.ID, "round", wv.RoundsStarted+1, "max", wv.MaxRounds)
}
