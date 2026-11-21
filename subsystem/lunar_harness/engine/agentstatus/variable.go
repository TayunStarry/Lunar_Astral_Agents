package agentstatus

// variable.go 智能体运行状态的常量、保持时长与进程级心跳状态。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// 状态名与前端 ACTIONS 表一一对应。
const (
	Idle       = "idle"
	Thinking   = "thinking"
	Message    = "message"
	Drawing    = "drawing"
	Searching  = "searching"
	Screenshot = "screenshot"
	Coding     = "coding"
	Storyboard = "storyboard"
	Watching   = "watching"
	Reading    = "reading"
	Music      = "music"
	Dazing     = "dazing"
	Diary      = "diary"
	Napping    = "napping"
	Sysop      = "sysop"
)

const (
	// HeartbeatInterval 心跳间隔：每 5 秒判定一次当前状态是否仍然有效。
	HeartbeatInterval = 5 * time.Second
	// defaultHold 未单独登记的状态保持时长。
	defaultHold = 2 * time.Minute
)

var (
	// stateMu 保护当前状态与到期时间
	stateMu sync.Mutex
	// currentState 当前人物状态；空串表示待机
	currentState string
	// expiresAt 当前状态的到期时间；模型仍在推理时由心跳顺延
	expiresAt time.Time
	// heartbeatOnce 保证全进程只有一个心跳协程
	heartbeatOnce sync.Once

	// holdByState 各状态的保持时长。
	// 瞬时状态保持较短，运行时状态给足时间；模型仍在推理时心跳会继续顺延。
	holdByState = map[string]time.Duration{
		Message:    4 * time.Second,
		Dazing:     20 * time.Second,
		Screenshot: 30 * time.Second,
		Diary:      2 * time.Minute,
		Thinking:   3 * time.Minute,
		Drawing:    3 * time.Minute,
		Searching:  3 * time.Minute,
		Coding:     3 * time.Minute,
		Reading:    3 * time.Minute,
		Music:      3 * time.Minute,
		Sysop:      3 * time.Minute,
		Storyboard: 5 * time.Minute,
		Watching:   5 * time.Minute,
		Napping:    5 * time.Minute,
	}

	// now 当前时间（测试可替换为固定时钟）
	now = time.Now
	// modelRunning 判断模型是否仍在推理（测试可替换）
	modelRunning = func() bool {
		_, running := agentbase.ActiveModelRole()
		return running
	}
	// broadcastState 状态下发（测试可替换）
	broadcastState = pushStateToHub
	// startHeartbeat 心跳启动（测试可替换为 no-op）
	startHeartbeat = startHeartbeatLoop
)
