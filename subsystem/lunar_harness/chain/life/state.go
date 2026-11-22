package life

import (
	"encoding/json"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// RequestEvent 登记一次强制生活事件：下一 Tick 优先执行指定事件。
// handles 为工具触发时携带的资源句柄。
func RequestEvent(eventID, instruction string, handles []string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	if eventByIDLocked(eventID) == nil {
		logger.Warn(Module, "[生活] 请求的强制事件 %s 未注册", eventID)
		return false
	}
	state.PendingEvent = eventID
	state.PendingInstruction = strings.TrimSpace(instruction)
	state.PendingHandles = cleanEventHandles(handles)
	saveStateLocked()
	logger.Info(Module, "[生活] 已登记强制事件 %s，下一 Tick 优先执行", eventID)
	return true
}

// cleanEventHandles 清洗强制事件携带的句柄。
func cleanEventHandles(handles []string) []string {
	out := make([]string, 0, len(handles))
	seen := map[string]bool{}
	for _, handle := range handles {
		handle = strings.TrimSpace(handle)
		if handle == "" || seen[handle] {
			continue
		}
		seen[handle] = true
		out = append(out, handle)
	}
	return out
}

// HasPendingEvent 是否有等待执行的强制事件。
func HasPendingEvent() bool {
	mu.Lock()
	defer mu.Unlock()
	return strings.TrimSpace(state.PendingEvent) != ""
}

// Init 载入生活状态并注册内置事件；可重复调用。
func Init() {
	mu.Lock()
	loadStateLocked()
	ensureDateLocked()
	registerBuiltinLocked()
	// 兼容旧状态：memory 已收敛为固定步骤，清掉历史遗留的强制事件，
	// 避免升级后仍尝试走事件分发。
	if state.PendingEvent == "memory" {
		state.PendingEvent, state.PendingInstruction = "", ""
		state.PendingHandles = nil
		saveStateLocked()
	}
	used := state.Used
	lastRecords := state.LastRecords
	active := state.Active
	mu.Unlock()
	logger.Info(Module, "[生活] 初始化完成，今日额度=%v，上次记录=%v", used, lastRecords)
	if active != nil {
		logger.Info(Module, "[生活] 发现未完成事件 %s，将在空闲 Tick 续跑", active.Event)
	}
}

// HasActiveRun 是否有未完成事件或未走完的回合。
func HasActiveRun() bool {
	mu.Lock()
	defer mu.Unlock()
	return state.Active != nil || state.Round != nil
}

// RoundInProgress 是否有回合正在推进。
func RoundInProgress() bool {
	mu.Lock()
	defer mu.Unlock()
	return state.Round != nil
}

// LastRoundSummary 最近一次完成的回合摘要，供外部观测。
func LastRoundSummary() (RoundSummary, bool) {
	mu.Lock()
	defer mu.Unlock()
	if state.LastRound == nil {
		return RoundSummary{}, false
	}
	return *state.LastRound, true
}

// Snapshot 返回只读快照。
func Snapshot() LifeSnapshot {
	mu.Lock()
	defer mu.Unlock()
	records := make(map[string]string, len(state.LastRecords))
	for kind, text := range state.LastRecords {
		records[kind] = text
	}
	out := LifeSnapshot{LastRecords: records, WishSummary: state.WishSummary}
	if state.Active != nil {
		out.ActiveEvent = state.Active.Event
	}
	return out
}

// IdleThreshold 返回生活冷却阈值。
func IdleThreshold() int {
	return idleThreshold
}

func loadStateLocked() {
	raw, ok := persistence.ReadFileBytes(stateFile)
	if !ok {
		state = State{Version: 1, Used: map[string]int{}, LastRecords: map[string]string{}}
		return
	}
	var saved State
	if err := json.Unmarshal(raw, &saved); err != nil {
		logger.Warn(Module, "[生活] 状态文件损坏，使用默认状态: %v", err)
		state = State{Version: 1, Used: map[string]int{}, LastRecords: map[string]string{}}
		return
	}
	if saved.Version == 0 {
		saved.Version = 1
	}
	if saved.Used == nil {
		saved.Used = map[string]int{}
	}
	if saved.LastRecords == nil {
		saved.LastRecords = map[string]string{}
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

// ensureDateLocked 跨自然日清零事件额度；生活记录与计划摘要保留。
func ensureDateLocked() {
	today := time.Now().Format("2006-01-02")
	if state.Date == today {
		return
	}
	state.Date = today
	state.Used = map[string]int{}
	state.LastRecords = map[string]string{}
	saveStateLocked()
	logger.Info(Module, "[生活] 跨日，事件额度与生活记录已清零")
}

func usedLocked(event string) int {
	return state.Used[event]
}
