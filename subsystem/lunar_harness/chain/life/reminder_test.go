package life

import (
	"testing"
	"time"
)

func reminderTestNow(hour, minute int) time.Time {
	loc := time.FixedZone("CST", 8*3600)
	return time.Date(2026, 12, 19, hour, minute, 0, 0, loc)
}

func TestClaimReminderSlotOncePerSlotAndDay(t *testing.T) {
	resetState(t)
	now := reminderTestNow(12, 30)
	dayKey := now.Format("2006-01-02")
	if !ClaimReminderSlot(now, dayKey, ReminderSlotLunch) {
		t.Fatalf("首次占用午餐时段应成功")
	}
	if ClaimReminderSlot(now.Add(2*time.Minute), dayKey, ReminderSlotLunch) {
		t.Errorf("同一时段当天不应重复占用")
	}
	mu.Lock()
	slot := state.Event.Slots[slotKey(dayKey, ReminderSlotLunch)]
	mu.Unlock()
	if slot.Status != "fired" {
		t.Errorf("占用后应把饭点槽位标记为 fired，实际 %q", slot.Status)
	}
	// 次日同一时段可再次占用
	next := now.AddDate(0, 0, 1)
	if !ClaimReminderSlot(next, next.Format("2006-01-02"), ReminderSlotLunch) {
		t.Errorf("次日午餐时段应可再次占用")
	}
}

func TestClaimReminderSlotYieldsToLifeSystem(t *testing.T) {
	resetState(t)
	now := reminderTestNow(18, 30)
	dayKey := now.Format("2006-01-02")
	mu.Lock()
	state.Event.Day = dayKey
	state.Event.Slots = map[string]EventSlot{
		slotKey(dayKey, ReminderSlotDinner): {Status: "planned", FireAt: now.Unix() + 60},
	}
	mu.Unlock()
	if ClaimReminderSlot(now, dayKey, ReminderSlotDinner) {
		t.Fatalf("生活系统已在同槽位计划事件时应让位")
	}
	// fired 同样让位
	mu.Lock()
	state.Event.Slots[slotKey(dayKey, ReminderSlotDinner)] = EventSlot{Status: "fired", FireAt: now.Unix()}
	mu.Unlock()
	if ClaimReminderSlot(now, dayKey, ReminderSlotDinner) {
		t.Errorf("生活系统已触发同槽位事件时应让位")
	}
}

func TestClaimReminderSlotTakesOverSkippedSlot(t *testing.T) {
	resetState(t)
	now := reminderTestNow(6, 40)
	dayKey := now.Format("2006-01-02")
	mu.Lock()
	state.Event.Day = dayKey
	state.Event.Slots = map[string]EventSlot{
		slotKey(dayKey, ReminderSlotBreakfast): {Status: "skipped"},
	}
	mu.Unlock()
	if !ClaimReminderSlot(now, dayKey, ReminderSlotBreakfast) {
		t.Fatalf("生活系统已放弃该槽位时桌面提醒应接管")
	}
	mu.Lock()
	slot := state.Event.Slots[slotKey(dayKey, ReminderSlotBreakfast)]
	mu.Unlock()
	if slot.Status != "fired" {
		t.Errorf("接管后槽位应写为 fired 阻止生活系统重复触发，实际 %q", slot.Status)
	}
}

func TestClaimReminderSlotRecentMealConflict(t *testing.T) {
	resetState(t)
	now := reminderTestNow(12, 20)
	dayKey := now.Format("2006-01-02")
	mu.Lock()
	state.Event.LastAt = now.Add(-10 * time.Minute).Unix()
	state.Event.LastCategory = EventMeal
	mu.Unlock()
	if ClaimReminderSlot(now, dayKey, ReminderSlotLunch) {
		t.Fatalf("最近 45 分钟内刚发生过吃饭事件时应避免重复提醒")
	}
	// 超过 45 分钟可正常占用
	mu.Lock()
	state.Event.LastAt = now.Add(-50 * time.Minute).Unix()
	mu.Unlock()
	if !ClaimReminderSlot(now, dayKey, ReminderSlotLunch) {
		t.Errorf("超过冲突窗口后应允许提醒")
	}
}

func TestClaimReminderSlotLateNightCompatibilityAndCrossMidnight(t *testing.T) {
	resetState(t)
	late := reminderTestNow(23, 30)
	dayKey := late.Format("2006-01-02")
	mu.Lock()
	state.Event.CategoryAt = map[string]int64{
		string(EventBedtime): late.Add(-30 * time.Minute).Unix(),
	}
	mu.Unlock()
	if ClaimReminderSlot(late, dayKey, ReminderSlotLateNight) {
		t.Fatalf("最近 90 分钟内生活系统刚触发睡前事件时应让位")
	}

	resetState(t)
	mu.Lock()
	state.Event.CategoryAt = map[string]int64{
		string(EventBedtime): late.Add(-100 * time.Minute).Unix(),
	}
	mu.Unlock()
	lateDayKey := late.Format("2006-01-02")
	if !ClaimReminderSlot(late, lateDayKey, ReminderSlotLateNight) {
		t.Fatalf("睡前事件已过窗口期时应允许深夜提醒")
	}
	// 次日 00:30 仍归属开始那天：同一晚不再触发
	afterMidnight := late.Add(60 * time.Minute)
	if ClaimReminderSlot(afterMidnight, lateDayKey, ReminderSlotLateNight) {
		t.Errorf("跨零点后同一晚深夜提醒不应重复占用")
	}
	// 下一晚（新的一天）可再次占用
	nextNightDayKey := late.AddDate(0, 0, 1).Format("2006-01-02")
	if !ClaimReminderSlot(late.AddDate(0, 0, 1), nextNightDayKey, ReminderSlotLateNight) {
		t.Errorf("下一晚深夜时段应可再次占用")
	}
}

func TestClaimReminderSlotRejectsUnknownSlot(t *testing.T) {
	resetState(t)
	now := reminderTestNow(12, 30)
	if ClaimReminderSlot(now, now.Format("2006-01-02"), "") {
		t.Errorf("空时段标识不应占用成功")
	}
	if ClaimReminderSlot(now, now.Format("2006-01-02"), "unknown-slot") {
		t.Errorf("未知时段标识不应占用成功")
	}
}
