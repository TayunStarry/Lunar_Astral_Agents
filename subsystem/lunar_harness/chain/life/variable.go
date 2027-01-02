package life

// variable.go 生活体系的常量、状态与依赖注入点。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/emotion"
)

const (
	// Module 生活体系日志模块名
	Module = "Life"
	// stateVersion 生活状态文件版本；新分支事件结构不与旧版状态兼容
	stateVersion = 2
	// idleActivation 生活激活阈值：空闲满 15 分钟才唤醒一次人格。
	// 判定按墙钟时长表达，具体 Tick 数由 SetTickInterval 按实际 Tick 间隔换算。
	idleActivation = 15 * time.Minute
	// defaultTickInterval 未注入 Tick 间隔时的默认值（与调度器 5Hz 一致）
	defaultTickInterval = 200 * time.Millisecond
)

var (
	// stateFile 生活状态文件（相对 LocalDir）
	stateFile = database.RelFor("life_state.json")
	mu        sync.Mutex
	state     = State{Version: stateVersion}
	// eventStateDirty 事件状态在人格回合里只改内存，等待下一次生活 Tick 落盘。
	eventStateDirty bool
	// tickInterval 当前 Tick 间隔（由人格链在启动时注入，默认按 5Hz 计）
	tickInterval = defaultTickInterval
	// idleThreshold 生活激活阈值（空闲 Tick 数，按 idleActivation 与 tickInterval 换算）
	idleThreshold = int(idleActivation / defaultTickInterval)

	// dialogueRoundsHook 各角色最近若干轮的成对交互（由 lunar 注入）
	dialogueRoundsHook func() []emotion.Round
	// idleHook 长时间空闲时唤醒一个人格（由 lunar 注入）
	idleHook func(persona string)
	// eventTurnHook 触发一次生活事件决策：唤醒指定行动者，传入开场气泡（如有）与私有的情境决策卡
	eventTurnHook func(turn EventTurn)
	// diaryHook 把待生成的真实事件记录交给随机选定的人格（临时运行时消息，不进历史）
	diaryHook func(persona, record string) bool

	// 固定步骤注入点，测试可替换为记录调用顺序的桩
	petStateStepHook  = applyPetStateStep
	moodStepHook      = updateMoodStep
	affectionStepHook = updateAffectionStep
	dailyMoodStepHook = applyDailyMoodStep
)
