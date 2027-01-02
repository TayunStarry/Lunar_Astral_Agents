package desktoppet

// reminder.go 桌面运行时提醒：时间提醒调度（饭点 / 深夜）与饥饿没钱提醒判定。
//
// 时间提醒：用户仍在电脑前时触发一次关心时机。
// 饥饿没钱提醒：月华又饿又买不起吃的、也没有现成库存时，把真实处境告诉她，
// 由月华自己开口回复用户来完成提醒；不再按自然日限制一次。
//
// 提醒不是琉璃名义的消息，也不是用户发言：它只是把「现在是哪个时段、用户还在
// 电脑前」作为运行时上下文交给月华，由月华直接对用户说话（与用户对话，而不是
// 回应另一个人格）。纯逻辑部分负责时段判定、去重与用户在场判定；饭点与深夜的
// 提醒完全由本流程负责，生活事件系统不再包含饭点与深夜主题。

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

// petReminderSource 桌面提醒内部消息来源（与 chain/persona 的内部来源白名单一致）。
const petReminderSource = "pet_reminder"

// petInteractionSource 「摸摸头」等亲近互动的内部提示来源（同样只进模型上下文）。
const petInteractionSource = "pet_interaction"

// petFeedingSource 用户在小卖铺投喂月华的内部提示来源（只进模型上下文，不广播、不归档）。
const petFeedingSource = "pet_feeding"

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

// hungerBrokeNoticeNeeded 判断月华是否陷入「肚子很饿、没钱买吃的、也没有现成食物」的境地。
// 星月币按最便宜食物价格判断：余额低于它时既买不起任何食物，也不会有自主购买动作。
func hungerBrokeNoticeNeeded(snap petstate.Status) bool {
	if snap.TotalInventory() > 0 {
		return false
	}
	return snap.SatietyOf(petstate.PersonaLunar) < petstate.StarvingThreshold &&
		snap.Coins < petstate.MinFoodPrice()
}

// hungerBrokeRetryDelayMS 提醒发送失败后的重试间隔，避免本机服务暂时不可用时每个节拍都重发。
const hungerBrokeRetryDelayMS int64 = 30 * 1000

// hungerBrokeNotifier 一次持续的「又饿又没钱」状态只通知月华一轮：
// 条件解除（吃过东西、有了星月币或拿到库存）后复位，当天再次陷入可再次触发。
type hungerBrokeNotifier struct {
	notified atomic.Bool
	retryAt  atomic.Int64
}

// Reset 在条件解除时复位通知闸门。
func (n *hungerBrokeNotifier) Reset() {
	n.notified.Store(false)
	n.retryAt.Store(0)
}

// TryClaim 尝试占用本轮通知名额；发送失败后的冷却期内返回 false。
func (n *hungerBrokeNotifier) TryClaim(nowMS int64) bool {
	if nowMS < n.retryAt.Load() {
		return false
	}
	if !n.notified.CompareAndSwap(false, true) {
		return false
	}
	n.retryAt.Store(0)
	return true
}

// Release 通知发送失败时释放名额，并延后一段时间再重试。
func (n *hungerBrokeNotifier) Release(nowMS int64) {
	n.retryAt.Store(nowMS + hungerBrokeRetryDelayMS)
	n.notified.Store(false)
}

// hungerNoMoneyPrompt 月华又饿又没钱买吃的时的运行时提示：不是要求她向玩家
// 索要食物，而是把真实处境告诉她，让她按自己的口吻向用户开口，由她的回复
// 自然完成提醒；不再按自然日限制，只要条件再次成立即可再次触发。
func hungerNoMoneyPrompt(snap petstate.Status) string {
	user := strings.TrimSpace(userDisplayName())
	if user == "" {
		user = "用户"
	}
	satiety := snap.SatietyOf(petstate.PersonaLunar)
	money := fmt.Sprintf("星月币已经用完（余额 %d）", snap.Coins)
	if snap.Coins > 0 {
		money = fmt.Sprintf("星月币只剩 %d，连最便宜的食物（%d 星月币）都买不起", snap.Coins, petstate.MinFoodPrice())
	}
	return fmt.Sprintf("## 饥饿提醒\n（这是系统此刻的状态提醒，不是%s发来的新消息：月华现在肚子很饿，饱食度只有 %d/%d，而且%s，小卖铺里也没有现成食物。请以月华自己的口吻直接向%s开口，让%s知道月华现在又饿又没钱买吃的了，自然、简短，可以撒娇或求助；不要复述这条提示，不要编造已经吃过东西。）",
		user, satiety, petstate.SatietyMax, money, user, user)
}
