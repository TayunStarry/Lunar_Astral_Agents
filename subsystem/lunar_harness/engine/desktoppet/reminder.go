package desktoppet

// reminder.go 时间提醒调度：饭点 / 深夜时段，用户仍在电脑前时触发琉璃身份的关心提示。
//
// 纯逻辑部分负责时段判定、去重与用户在场判定；由装配层注入生活系统兼容钩子
// （ClaimSlot）与内容生成通道。时段与 chain/life 的早 / 午 / 晚餐槽位对齐，
// 避免与月华琉璃原有生活系统在同一时段重复触发。

import (
	"fmt"
	"strings"
	"sync"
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
	// ID 与生活系统槽位对齐的标识。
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

// reminderSlots 提醒时段（饭点与生活系统 mealSpecs 食用时间对齐，另设深夜时段）。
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
	// AgentPrompt 以琉璃身份发给月华的内部调度消息：告诉月华此刻该做出什么关心反应。
	AgentPrompt string
}

// ReminderBridge 桌面提醒与生活系统 / 后端智能体的兼容桥。
type ReminderBridge struct {
	// ClaimSlot 向生活系统登记并占用槽位；返回 false 表示生活系统已在同槽位
	// 计划或触发过事件，本次应放弃以避免重复提醒。
	ClaimSlot func(now time.Time, dayKey, slotID string) bool
	// Generate 把内部提示交给月华智能体（异步；不展示在桌宠头上）。
	Generate func(prompt reminderPrompt)
}

var (
	reminderBridgeMu  sync.RWMutex
	reminderBridge    ReminderBridge
	reminderBridgeSet bool
)

// SetReminderBridge 注入提醒兼容桥（由装配层调用）。
func SetReminderBridge(bridge ReminderBridge) {
	reminderBridgeMu.Lock()
	reminderBridge = bridge
	reminderBridgeSet = true
	reminderBridgeMu.Unlock()
}

func currentReminderBridge() ReminderBridge {
	reminderBridgeMu.RLock()
	defer reminderBridgeMu.RUnlock()
	if !reminderBridgeSet {
		return ReminderBridge{}
	}
	return reminderBridge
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
	bridge := currentReminderBridge()
	if bridge.ClaimSlot != nil && !bridge.ClaimSlot(now, dayKey, slot.ID) {
		// 生活系统已在同一时段安排事件：标记为已处理，避免反复询问。
		s.fired[key] = true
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

// careActionText 琉璃提示月华此刻应做出的关心反应。
func careActionText(kind reminderKind) string {
	switch kind {
	case reminderBreakfast:
		return "提醒 TA 记得吃早饭，别空着肚子忙"
	case reminderLunch:
		return "提醒 TA 先放下手头的事，好好吃顿午饭"
	case reminderDinner:
		return "提醒 TA 别随便对付，吃点热乎的晚饭"
	case reminderLateNight:
		return "提醒 TA 忙完这点就早点休息，别熬太晚"
	default:
		return "关心一下 TA 有没有照顾好自己"
	}
}

// careAgentPrompt 以琉璃身份写给月华的内部调度消息：说明时段与用户状态，
// 提示月华该做出什么关心反应。消息只进入模型上下文，不展示在桌宠头上。
func careAgentPrompt(slot reminderSlot) string {
	user := strings.TrimSpace(userDisplayName())
	if user == "" {
		user = "用户"
	}
	return fmt.Sprintf("琉璃：现在是%s，%s还在电脑前呢。月华，去%s吧～",
		slot.Label, user, careActionText(slot.Kind))
}
