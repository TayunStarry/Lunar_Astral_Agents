package life

// state.go 生活状态的载入、落盘与对外只读访问。

import (
	"encoding/json"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// Init 载入生活状态；可重复调用。
func Init() {
	mu.Lock()
	loadStateLocked()
	active := state.Event.Active
	resumePending = active != nil && !active.Completed && active.Day == state.Event.Day &&
		active.StepRounds > 0 && active.StepRound >= 1 && active.StepRound < active.StepRounds
	resuming := resumePending
	mu.Unlock()
	logger.Info(Module, "[生活] 初始化完成")
	if resuming {
		logger.Info(Module, "[生活] 检测到未演完的事件步骤，将在昼夜允许时续演剩余轮次")
	}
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
	eventStateDirty = false
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		logger.Warn(Module, "[生活] 状态序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(stateFile, raw); err != nil {
		logger.Warn(Module, "[生活] 状态写入失败: %v", err)
	}
}

// nextIdlePersona 下一次空闲唤醒谁：在两个人格之间交替。
func nextIdlePersona() string {
	mu.Lock()
	defer mu.Unlock()
	if state.LastWakePersona == agentinfo.PersonaLunar {
		return agentinfo.PersonaCrystal
	}
	return agentinfo.PersonaLunar
}

// markWoke 记录本次空闲唤醒。
func markWoke(now time.Time, persona string) {
	mu.Lock()
	state.LastWakeAt = now.Unix()
	state.LastWakePersona = persona
	saveStateLocked()
	mu.Unlock()
}

// StatusLine 生活状态的单行摘要：运行实况「活动」面板用它显示最近一次空闲唤醒。
//
// 只读取状态，不做任何判定；没有记录时给出明确空态。
func StatusLine() string {
	mu.Lock()
	persona := state.LastWakePersona
	at := state.LastWakeAt
	mu.Unlock()

	if at <= 0 || persona == "" {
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
	if speaker := speakerOf(persona); speaker != "" {
		return fmt.Sprintf("空闲唤醒 %s · %s", speaker, when)
	}
	return fmt.Sprintf("空闲唤醒 · %s", when)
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
