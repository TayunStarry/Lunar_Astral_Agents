package life

// reminder.go 桌面时间提醒与生活系统的兼容判定。
//
// 桌面悬浮窗在饭点 / 深夜检测到用户仍在电脑前时，会先调用 ClaimReminderSlot
// 占用对应时段：
//   - 生活系统已在同一饭点槽位计划（planned）或触发（fired）事件 → 返回 false，
//     桌面不再重复提醒；
//   - 生活系统已放弃或尚未掷点 → 桌面占用该槽位（标记 fired），生活系统本轮
//     饭点事件不会再次触发；
//   - 最近 45 分钟刚出现过吃饭 / 点心事件 → 同样让位，避免短时间内重复关心；
//   - 深夜时段检查最近 90 分钟的睡前事件，避免与生活系统的睡前话题撞车。
// 判定结果写入生活状态并异步落盘，重启后同一时段也不会重复提醒。

import (
	"strings"
	"time"
)

// 桌面提醒时段标识（与 desktoppet 的提醒槽位 ID 保持一致）。
const (
	ReminderSlotBreakfast = "breakfast"
	ReminderSlotLunch     = "lunch"
	ReminderSlotDinner    = "dinner"
	ReminderSlotLateNight = "latenight"
)

// 兼容判定的冷却与保留窗口。
const (
	reminderMealConflictWindow = 45 * time.Minute
	reminderBedtimeWindow      = 90 * time.Minute
	reminderMarkRetention      = 7 * 24 * time.Hour
)

// ClaimReminderSlot 尝试占用一次桌面提醒时段。
//
// dayKey 为提醒归属日期（深夜跨零点时归属开始那天），slotID 为时段标识。
// 返回 true 表示可以触发桌面提醒；false 表示与生活系统冲突或本时段已提醒过。
func ClaimReminderSlot(now time.Time, dayKey, slotID string) bool {
	slotID = strings.TrimSpace(slotID)
	if slotID == "" {
		return false
	}
	if strings.TrimSpace(dayKey) == "" {
		dayKey = now.Format("2006-01-02")
	}
	mu.Lock()
	defer mu.Unlock()

	if state.Event.PetReminderMarks == nil {
		state.Event.PetReminderMarks = make(map[string]int64)
	}
	markKey := dayKey + "|" + slotID
	if _, exists := state.Event.PetReminderMarks[markKey]; exists {
		return false
	}

	dirty := ensureEventDayLocked(now)
	day := now.Format("2006-01-02")
	switch slotID {
	case ReminderSlotBreakfast, ReminderSlotLunch, ReminderSlotDinner:
		if slot, exists := state.Event.Slots[slotKey(day, slotID)]; exists {
			switch slot.Status {
			case "planned", "fired", "missed":
				if dirty {
					markEventStateDirtyLocked()
				}
				return false
			}
		}
		// 最近刚发生过吃饭 / 点心生活事件：让位，避免短时间重复关心。
		if state.Event.LastAt > 0 && now.Unix()-state.Event.LastAt < int64(reminderMealConflictWindow/time.Second) {
			switch state.Event.LastCategory {
			case EventMeal, EventSnack:
				if dirty {
					markEventStateDirtyLocked()
				}
				return false
			}
		}
		// 占用饭点槽位：生活系统在同一窗口内不会再次触发饭点事件。
		state.Event.Slots[slotKey(day, slotID)] = EventSlot{Status: "fired", FireAt: now.Unix()}
	case ReminderSlotLateNight:
		if at := state.Event.CategoryAt[string(EventBedtime)]; at > 0 && now.Unix()-at < int64(reminderBedtimeWindow/time.Second) {
			if dirty {
				markEventStateDirtyLocked()
			}
			return false
		}
	default:
		if dirty {
			markEventStateDirtyLocked()
		}
		return false
	}

	state.Event.PetReminderMarks[markKey] = now.Unix()
	pruneReminderMarksLocked(now)
	markEventStateDirtyLocked()
	return true
}

// pruneReminderMarksLocked 清理过期的桌面提醒占用记录。
func pruneReminderMarksLocked(now time.Time) {
	cutoff := now.Add(-reminderMarkRetention).Unix()
	for key, at := range state.Event.PetReminderMarks {
		if at < cutoff {
			delete(state.Event.PetReminderMarks, key)
		}
	}
}
