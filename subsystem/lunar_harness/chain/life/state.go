package life

// state.go 生活状态的载入、落盘与对外只读访问。

import (
	"encoding/json"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// Init 载入生活状态；可重复调用。
func Init() {
	mu.Lock()
	loadStateLocked()
	ensureDateLocked()
	pending := len(state.BiliPending)
	unsolved := len(state.BiliReplyPending)
	mu.Unlock()
	logger.Info(Module, "[生活] 初始化完成，待投递 B 站消息 %d 条，待回帖 %d 条", pending, unsolved)
}

// IdleThreshold 返回生活激活阈值（空闲 Tick 数）。
func IdleThreshold() int {
	mu.Lock()
	defer mu.Unlock()
	return idleThreshold
}

func loadStateLocked() {
	raw, ok := persistence.ReadFileBytes(stateFile)
	if !ok {
		state = State{Version: 1}
		return
	}
	var saved State
	if err := json.Unmarshal(raw, &saved); err != nil {
		logger.Warn(Module, "[生活] 状态文件损坏，使用默认状态: %v", err)
		state = State{Version: 1}
		return
	}
	if saved.Version == 0 {
		saved.Version = 1
	}
	state = saved
}

func saveStateLocked() {
	state.Version = 1
	state.UpdatedAt = time.Now().Unix()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		logger.Warn(Module, "[生活] 状态序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(stateFile, raw); err != nil {
		logger.Warn(Module, "[生活] 状态写入失败: %v", err)
	}
}

// ensureDateLocked 跨自然日刷新日期；愿望摘要保留。
func ensureDateLocked() {
	today := time.Now().Format("2006-01-02")
	if state.Date == today {
		return
	}
	state.Date = today
	saveStateLocked()
}

// planDueLocked 判断本次激活是否需要产出规划。
func planDueLocked(now time.Time) bool {
	if state.LastPlanAt <= 0 {
		return true
	}
	return now.Sub(time.Unix(state.LastPlanAt, 0)) >= planCooldown
}

// markPlanned 记录本次规划时间、归属与正文摘要（供运行实况与 TUI 观测）。
func markPlanned(now time.Time, owner, category, text string) {
	mu.Lock()
	state.LastPlanAt = now.Unix()
	state.LastPlanOwner = owner
	state.LastPlanText = text
	state.LastActivity = activityLabel(category, text)
	state.LastActivityKind = activityKindPlan
	state.LastActivityAt = now.Unix()
	saveStateLocked()
	mu.Unlock()
}

// lastPlanText 上一条规划的正文；没有记录时返回空串。
func lastPlanText() string {
	mu.Lock()
	defer mu.Unlock()
	return state.LastPlanText
}

// markIdle 记录一次纯空闲活动（发呆 / 逛街 / 休息）：不调用模型、不推送消息。
func markIdle(now time.Time, label string) {
	mu.Lock()
	state.LastActivity = label
	state.LastActivityKind = activityKindIdle
	state.LastActivityAt = now.Unix()
	saveStateLocked()
	mu.Unlock()
}

// StatusLine 生活状态的单行摘要：运行实况「活动」面板用它显示生活侧刚做了什么。
//
// 只读取状态，不做任何判定；没有记录时给出明确空态。
func StatusLine() string {
	mu.Lock()
	kind := state.LastActivityKind
	label := state.LastActivity
	owner := state.LastPlanOwner
	at := state.LastActivityAt
	mu.Unlock()

	if at <= 0 || label == "" {
		return "尚无生活记录"
	}
	ago := time.Since(time.Unix(at, 0))
	if ago < 0 {
		ago = 0
	}
	when := elapsedLabel(ago) + " 前"
	if ago < time.Minute {
		when = "刚刚"
	}
	if kind == activityKindPlan {
		if speaker := speakerOf(owner); speaker != "" {
			return fmt.Sprintf("规划「%s」由 %s 接手 · %s", label, speaker, when)
		}
		return fmt.Sprintf("规划「%s」· %s", label, when)
	}
	return fmt.Sprintf("%s · %s", label, when)
}

// activityLabel 规划类别到中文标签；类别未知时直接用原文（不隐藏信息）。
func activityLabel(category, text string) string {
	switch category {
	case planCategoryWatch:
		return "看视频"
	case "paint":
		return "画画"
	case "music":
		return "唱歌"
	case "perform":
		return "演绎"
	case "forum":
		return "逛论坛"
	case "web":
		return "上网看看"
	case "file_edit":
		return "整理文件"
	case "story":
		return "写故事"
	case "config":
		return "调配置"
	}
	if category != "" {
		return category
	}
	if text != "" {
		return text
	}
	return "规划"
}

// speakerOf 人格标识到称呼。
func speakerOf(persona string) string {
	switch persona {
	case agentinfo.PersonaLunar:
		return agentinfo.SpeakerLunar
	case agentinfo.PersonaCrystal:
		return agentinfo.SpeakerCrystal
	}
	return ""
}

// elapsedLabel 时长的口语写法：秒 / 分 / 小时。
func elapsedLabel(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	}
}
