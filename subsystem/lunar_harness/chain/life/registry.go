package life

import (
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// SetWishHooks 注入愿望判定能力（由 lunar 包提供，避免包循环依赖）。
func SetWishHooks(due func() int, upcoming func(time.Time, time.Duration) string) {
	mu.Lock()
	defer mu.Unlock()
	wishDueHook = due
	wishUpcomingHook = upcoming
}

// SetDialogueRoundsProvider 注入各角色最近若干轮对话读取能力（由 lunar 包提供）。
func SetDialogueRoundsProvider(provider func() []wishchain.Round) {
	mu.Lock()
	defer mu.Unlock()
	dialogueRoundsHook = provider
}

// SetUtteranceHooks 注入生活发言的投递能力：
//   - push 以月华名义推送到前端并写入近期记忆；
//   - record 只写入近期记忆，不推送前端。
func SetUtteranceHooks(push, record func(string)) {
	mu.Lock()
	defer mu.Unlock()
	if push != nil {
		pushUtteranceHook = push
	}
	if record != nil {
		recordUtteranceHook = record
	}
}

// RegisterEvent 注册生活事件；重复 ID 忽略。
func RegisterEvent(event Event) {
	if event == nil || event.ID() == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	for _, item := range registry {
		if item.ID() == event.ID() {
			return
		}
	}
	registry = append(registry, event)
}

func registerBuiltinLocked() {
	builtins := []Event{
		newDazeEvent(),
		newWatchEvent(),
		newForumEvent(),
		newCreativeEvent(),
		newStoryboardEvent(),
		newDiaryEvent(),
		newSpeakEvent(),
	}
	for _, event := range builtins {
		if eventByIDLocked(event.ID()) != nil {
			continue
		}
		registry = append(registry, event)
	}
}

func eventByID(id string) Event {
	mu.Lock()
	defer mu.Unlock()
	return eventByIDLocked(id)
}

func eventByIDLocked(id string) Event {
	for _, event := range registry {
		if event.ID() == id {
			return event
		}
	}
	return nil
}

// availableEventsLocked 返回当前仍有额度、可作为日常选项的事件类型。
//
// daze 不是可选事件（它由 50% 概率或额度耗尽直接触发）；额度 <= 0 的事件
// 只接受强制触发；日记额外受 24 小时窗口约束。调用方需持有 life 锁。
func availableEventsLocked(now time.Time) []Event {
	available := make([]Event, 0, len(registry))
	for _, event := range registry {
		if eventHasQuotaLocked(event, now) {
			available = append(available, event)
		}
	}
	return available
}

// eventHasQuotaLocked 判断事件是否仍可作为日常选项。
func eventHasQuotaLocked(event Event, now time.Time) bool {
	if event == nil {
		return false
	}
	if event.DailyQuota() <= 0 {
		return false
	}
	if event.ID() == "diary" && !diaryDueLocked(now) {
		return false
	}
	return usedLocked(event.ID()) < event.DailyQuota()
}

// containsEvent 判断候选列表里是否有指定 ID。
func containsEvent(events []Event, id string) bool {
	for _, event := range events {
		if event.ID() == id {
			return true
		}
	}
	return false
}

// recordsOf 返回「刚刚做过的事」清单，供智能体输入使用。
//
// 优先读当日活动条目（按事件类型分条、跨日自动清空）；
// 没有活动条目时回退到生活状态里的记录，保证测试与强制事件仍有上下文。
func recordsOf(env Env) []string {
	entries := activity.Entries()
	if len(entries) > 0 {
		out := make([]string, 0, len(entries))
		for _, entry := range entries {
			out = append(out, entry.Label+"："+entry.Text)
		}
		return out
	}
	if len(env.LastRecords) == 0 {
		return nil
	}
	out := make([]string, 0, len(env.LastRecords))
	for _, text := range env.LastRecords {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// eventLabel 事件类型的中文展示名。
func eventLabel(id string) string {
	switch id {
	case "watch":
		return "看视频"
	case "forum":
		return "逛互助论坛"
	case "creative":
		return "创作"
	case "diary":
		return "写日记"
	case "speak":
		return "随口说一句"
	case "storyboard":
		return "演绎故事"
	case "daze":
		return "发呆"
	default:
		return id
	}
}

func envFromStateLocked(now time.Time) Env {
	// 注意：这里不再注入最新用户发言。生活事件（尤其创作）需要方向时，
	// 统一读取心愿链路的愿望清单，不从对话历史截取。
	records := make(map[string]string, len(state.LastRecords))
	for kind, text := range state.LastRecords {
		records[kind] = text
	}
	return Env{Now: now, LastRecords: records, MoodLabel: wishchain.SnapshotMood().Label}
}
