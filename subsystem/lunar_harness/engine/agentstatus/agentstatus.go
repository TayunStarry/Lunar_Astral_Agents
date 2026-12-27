package agentstatus

// agentstatus.go 智能体运行状态广播与心跳。
//
// 状态点由智能体自己在开始工作时上报：前端人物引擎只消费这里发出的
// {"type":"engine","data":{"type":"agent_status","payload":{"state":…}}}，
// 状态由智能体上报，不根据聊天消息、代码块或活动记录反推。
//
// 心跳机制（每 5 秒一次）：
//   - 模型仍在推理时顺延当前状态，长任务不会因为固定超时被切回待机；
//   - 模型停止且状态到期后广播待机，瞬时状态（发消息 / 发呆）很快收尾；
//   - 新的状态上报立即覆盖旧状态，以新状态为准；
//   - 顶层工作结束时调用 Clear 主动收尾，不必等状态到期。
//
// 帧格式与前端人物引擎的指令解包一致：
// WSResponse{Type:"engine", Data:{type, source, payload}}。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/runmode"
	"LunarSubsystem/LunarHarness/engine/websocket"
)

// Push 上报一次人物状态：立即下发，并启动 5 秒心跳。
// 状态名与前端 ACTIONS 表一一对应；空串忽略，idle 等同于主动收尾。
func Push(state string) {
	if state == "" || runmode.PureServerMode() {
		return
	}
	if state == Idle {
		Clear("")
		return
	}

	stateMu.Lock()
	currentState = state
	expiresAt = now().Add(holdFor(state))
	stateMu.Unlock()

	startHeartbeat()
	broadcastState(state)
}

// Current 返回当前人物状态；空串表示待机。
// 供调用方在切换到子任务状态前判断是否应保留上层创作状态（分镜 / 演奏）。
func Current() string {
	stateMu.Lock()
	defer stateMu.Unlock()
	return currentState
}

// Touch 续期同一状态；当前状态不同则按新状态上报。
// 供周期性推进的链路使用：已处于目标状态时只续期，不反复广播。
func Touch(state string) {
	if state == "" || state == Idle || runmode.PureServerMode() {
		return
	}
	stateMu.Lock()
	if currentState == state {
		expiresAt = now().Add(holdFor(state))
		stateMu.Unlock()
		return
	}
	stateMu.Unlock()

	Push(state)
}

// Clear 主动结束状态；仅当当前状态仍为 expected 时才恢复待机。
// expected 为空表示不校验当前状态（用于显式 idle）。
func Clear(expected string) {
	if runmode.PureServerMode() {
		return
	}
	stateMu.Lock()
	if currentState == "" || (expected != "" && currentState != expected) {
		stateMu.Unlock()
		return
	}
	currentState = ""
	expiresAt = time.Time{}
	stateMu.Unlock()

	broadcastState(Idle)
}

// PauseForPureServerMode 进入纯服务器模式：静默收尾当前人物状态，不向前端广播。
func PauseForPureServerMode() {
	stateMu.Lock()
	currentState = ""
	expiresAt = time.Time{}
	stateMu.Unlock()
}

// holdFor 返回状态的基础保持时长。
func holdFor(state string) time.Duration {
	if hold, ok := holdByState[state]; ok {
		return hold
	}
	return defaultHold
}

// startHeartbeatLoop 启动全进程唯一的心跳协程。
func startHeartbeatLoop() {
	heartbeatOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(HeartbeatInterval)
			defer ticker.Stop()
			for range ticker.C {
				heartbeatTick()
			}
		}()
	})
}

// heartbeatTick 判定一次当前状态是否仍然有效。
func heartbeatTick() {
	current := now()

	if runmode.PureServerMode() {
		stateMu.Lock()
		currentState = ""
		expiresAt = time.Time{}
		stateMu.Unlock()
		return
	}

	stateMu.Lock()
	state := currentState
	if state == "" {
		stateMu.Unlock()
		return
	}
	// 已过期就不再复活：避免无关的后台模型调用把早已结束的状态重新顶上来。
	if current.After(expiresAt) {
		currentState = ""
		expiresAt = time.Time{}
		stateMu.Unlock()
		broadcastState(Idle)
		return
	}
	// 未过期且模型仍在推理：顺延保持时间，覆盖绘画 / 看视频 / 沉思这类长任务。
	if modelRunning() {
		if next := current.Add(holdFor(state)); next.After(expiresAt) {
			expiresAt = next
		}
	}
	stateMu.Unlock()

	// 心跳重播同一状态：前端据此刷新存活时间。
	broadcastState(state)
}

// pushStateToHub 把状态广播给全部前端。
// 集线器未初始化（测试 / 无前端模式）时静默忽略。
func pushStateToHub(state string) {
	if runmode.PureServerMode() || websocket.Instance == nil {
		return
	}
	websocket.Instance.BroadcastMessage("engine", map[string]any{
		"type":    "agent_status",
		"source":  "agent",
		"payload": map[string]any{"state": state},
	})
}
