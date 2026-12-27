package desktoppet

// reminder.go 时间提醒调度：饭点 / 深夜时段，用户仍在电脑前时触发一次关心时机。
//
// 提醒不是琉璃名义的消息，也不是用户发言：它只是把「现在是哪个时段、用户还在
// 电脑前」作为运行时上下文交给月华，由月华直接对用户说话（与用户对话，而不是
// 回应另一个人格）。纯逻辑部分负责时段判定、去重与用户在场判定；饭点与深夜的
// 提醒完全由本流程负责，生活事件系统不再包含饭点与深夜主题。

import (
	"fmt"
	"strings"
	"time"
)

// petReminderSource 桌面提醒内部消息来源（与 chain/persona 的内部来源白名单一致）。
const petReminderSource = "pet_reminder"

// petInteractionSource 「摸摸头」等亲近互动的内部提示来源（同样只进模型上下文）。
const petInteractionSource = "pet_interaction"

// reminderKind 提醒时段类别。
type reminderKind int

const (
	reminderBreakfast reminderKind = iota + 1
	reminderLunch
	reminderDinner
	reminderLateNight
)

// reminderSlot 提醒时段定义。
type reminderSlot struct {
	// ID 时段标识。
	ID string
	// Label 时段名。
	Label string
	// StartMin 当天起始分钟（深夜跨零点时使用 23*60 起算）。
	StartMin int
	// Window 窗口长度（分钟）。
	Window int
	// Kind 类别。
	Kind reminderKind
}

// reminderSlots 提醒时段：早餐、午餐、晚餐与深夜。
func reminderSlots() []reminderSlot {
	return []reminderSlot{
		{ID: "breakfast", Label: "早餐时间", StartMin: 6 * 60, Window: 70, Kind: reminderBreakfast},
		{ID: "lunch", Label: "午餐时间", StartMin: 12 * 60, Window: 80, Kind: reminderLunch},
		{ID: "dinner", Label: "晚餐时间", StartMin: 18 * 60, Window: 85, Kind: reminderDinner},
		{ID: "latenight", Label: "深夜", StartMin: 23 * 60, Window: 150, Kind: reminderLateNight},
	}
}

// reminderSlotAt 返回给定时刻命中的提醒时段与归属日期键。
func reminderSlotAt(now time.Time) (reminderSlot, string, bool) {
	minute := now.Hour()*60 + now.Minute()
	dayKey := now.Format("2006-01-02")
	for _, slot := range reminderSlots() {
		if slot.Kind == reminderLateNight {
			// 23:00 - 次日 01:30：零点后仍归属开始那一天，保证一晚只提醒一次。
			if now.Hour() < 2 {
				minute += 24 * 60
				dayKey = now.AddDate(0, 0, -1).Format("2006-01-02")
			}
		}
		if minute >= slot.StartMin && minute < slot.StartMin+slot.Window {
			return slot, dayKey, true
		}
	}
	return reminderSlot{}, "", false
}

// reminderPrompt 一次待触发的提醒：内容只发给月华，不展示在桌宠头上。
type reminderPrompt struct {
	SlotID    string
	SlotLabel string
	DayKey    string
	Kind      reminderKind
	// AgentPrompt 交给月华的运行时提醒：点出时段与用户状态，让月华直接对用户开口。
	AgentPrompt string
}

// reminderScheduler 时间提醒调度器（纯逻辑）。
type reminderScheduler struct {
	cfg   petConfig
	fired map[string]bool
}

func newReminderScheduler(cfg petConfig) *reminderScheduler {
	cfg.normalize()
	return &reminderScheduler{cfg: cfg, fired: make(map[string]bool)}
}

// Tick 检查一次提醒。
//
// userIdle 为用户距最后一次输入操作的时长：超过阈值视为不在电脑前，跳过本次
// 判定且不占用槽位；busy 为桌宠正在被拖拽或处于高优先交互，避免打断。
func (s *reminderScheduler) Tick(now time.Time, userIdle time.Duration, busy bool) *reminderPrompt {
	if busy {
		return nil
	}
	if userIdle > time.Duration(s.cfg.reminderActiveIdleMS)*time.Millisecond {
		// 用户不在电脑前：不触发，也不占用槽位。
		return nil
	}
	slot, dayKey, ok := reminderSlotAt(now)
	if !ok {
		return nil
	}
	key := dayKey + "|" + slot.ID
	if s.fired[key] {
		return nil
	}
	s.fired[key] = true
	return &reminderPrompt{
		SlotID:      slot.ID,
		SlotLabel:   slot.Label,
		DayKey:      dayKey,
		Kind:        slot.Kind,
		AgentPrompt: careAgentPrompt(slot),
	}
}

// careAgentPrompt 生成交给月华的运行时提醒：说明时段与用户仍在电脑前的事实，
// 让月华以自己的口吻直接提醒用户（不是用户新消息，也不是琉璃的发言或转述）。
func careAgentPrompt(slot reminderSlot) string {
	user := strings.TrimSpace(userDisplayName())
	if user == "" {
		user = "用户"
	}
	action := "自然关心一下对方"
	switch slot.Kind {
	case reminderBreakfast:
		action = "提醒对方吃早餐，别空着肚子"
	case reminderLunch:
		action = "提醒对方按时吃午饭，别忙到忘了"
	case reminderDinner:
		action = "提醒对方吃晚饭，别饿着"
	case reminderLateNight:
		action = "提醒对方别熬太晚，早点休息睡觉"
	}
	return fmt.Sprintf("## 时间提醒\n（这是系统此刻的提醒，不是对方发来的新消息：现在是%s，%s还在电脑前。请以月华自己的口吻直接对%s说一句自然、简短的话，%s。不要复述这条提示。）",
		slot.Label, user, user, action)
}