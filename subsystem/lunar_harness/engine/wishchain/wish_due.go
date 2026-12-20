package wishchain

// wish_due.go 愿望清单展示、到期通知与结算。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// FormatList 返回供运行时消息展示的完整愿望清单（按优先级从高到低）。
func FormatList() string {
	items := List()
	if len(items) == 0 {
		return "【愿望清单】当前没有待实现的愿望。"
	}
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("【愿望清单】（优先级 0 最高，共 %d 条）", len(items)))
	for _, item := range items {
		builder.WriteString("\n")
		builder.WriteString(formatWishLine(item))
	}
	return builder.String()
}

// ConsumeDue 取出发送过到期通知的愿望；宽限期内不算逾期。
func ConsumeDue(now time.Time) []DueNotice {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	notices := make([]DueNotice, 0)
	for index := range state.Wishes {
		item := &state.Wishes[index]
		if item.Status != StatusPending || item.Notified {
			continue
		}
		due, ok := ParseDue(item.Due)
		if !ok || now.Before(due) {
			continue
		}
		item.Notified = true
		notices = append(notices, DueNotice{
			Wish:    *item,
			Overdue: now.Sub(due) > GraceDuration,
			At:      now,
		})
	}
	if len(notices) > 0 {
		saveLocked()
		logger.Info(Module, "[愿望] %d 条愿望到期，已生成提醒", len(notices))
	}
	return notices
}

// Settle 执行一轮愿望结算：把延期 / 临近 / 完成 / 逾期映射为心情偏移。
//
// 已完成的愿望只在「完成 + 心情结算」都完成后才被清除，避免重复计算。
func Settle(now time.Time) Settlement {
	// 心情锚点未就绪时先尝试初始化；失败则本轮不施加联动，标记留在下一轮重试。
	mu.Lock()
	ready := initialized
	mu.Unlock()
	if !ready {
		_ = Init(context.Background())
	}
	type candidate struct {
		wishID string
		reason string
		label  string
	}
	mu.Lock()
	ensureLoadedLocked()
	candidates := make([]candidate, 0)
	for index := range state.Wishes {
		item := &state.Wishes[index]
		if item.Status == StatusCompleted {
			if !item.CompletedSettled {
				candidates = append(candidates, candidate{wishID: item.ID, reason: "completed", label: "满足"})
			}
			continue
		}
		if item.PostponedCount > item.PostponedSettled {
			candidates = append(candidates, candidate{wishID: item.ID, reason: "postponed", label: "遗憾"})
		}
		due, ok := ParseDue(item.Due)
		if !ok {
			continue
		}
		if !item.NearSettled && !item.Notified && !now.Before(due.Add(-NearWindow)) && now.Before(due) {
			candidates = append(candidates, candidate{wishID: item.ID, reason: "near", label: "开心"})
		}
		// 逾期不销毁、不设一次性标记：每一次结算都重新施加失望，
		// 直到愿望被完成或删除。
		if now.After(due.Add(GraceDuration)) {
			candidates = append(candidates, candidate{wishID: item.ID, reason: "overdue", label: "失望"})
		}
	}
	mu.Unlock()
	if len(candidates) == 0 {
		return Settlement{}
	}

	applied := make([]MoodChange, 0, len(candidates))
	settled := make(map[string]map[string]bool)
	for _, item := range candidates {
		if !NudgeAllMoods(item.label, moodStrength(item.reason)) {
			continue
		}
		applied = append(applied, MoodChange{WishID: item.wishID, Reason: item.reason, Label: item.label})
		if settled[item.wishID] == nil {
			settled[item.wishID] = map[string]bool{}
		}
		settled[item.wishID][item.reason] = true
	}

	mu.Lock()
	defer mu.Unlock()
	removed := make([]string, 0)
	kept := make([]Wish, 0, len(state.Wishes))
	for _, item := range state.Wishes {
		if reasons := settled[item.ID]; len(reasons) > 0 {
			if reasons["postponed"] {
				item.PostponedSettled = item.PostponedCount
			}
			if reasons["near"] {
				item.NearSettled = true
			}
			if reasons["completed"] {
				item.CompletedSettled = true
			}
		}
		if item.Status == StatusCompleted && item.CompletedSettled {
			removed = append(removed, item.ID)
			continue
		}
		kept = append(kept, item)
	}
	state.Wishes = kept
	saveLocked()
	if len(applied) > 0 {
		logger.Info(Module, "[心愿] 本轮结算 %d 项愿望联动，清除已完成 %d 条", len(applied), len(removed))
	}
	return Settlement{Applied: applied, Removed: removed}
}
