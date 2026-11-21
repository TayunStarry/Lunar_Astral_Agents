package agentstatus

import (
	"testing"
	"time"
)

// TestHeartbeatKeepsRunningStateAndExpiresTransient 心跳必须区分瞬时状态与运行时状态：
// 瞬时状态到期回待机，模型仍在推理时运行时状态持续顺延，新状态立即覆盖旧状态。
func TestHeartbeatKeepsRunningStateAndExpiresTransient(t *testing.T) {
	savedNow := now
	savedBroadcast := broadcastState
	savedModel := modelRunning
	savedStart := startHeartbeat
	t.Cleanup(func() {
		now = savedNow
		broadcastState = savedBroadcast
		modelRunning = savedModel
		startHeartbeat = savedStart
		resetForTest()
	})

	clock := time.Unix(1700000000, 0)
	now = func() time.Time { return clock }
	startHeartbeat = func() {}
	var states []string
	broadcastState = func(state string) { states = append(states, state) }
	running := false
	modelRunning = func() bool { return running }
	resetForTest()

	Push(Message)
	assertLastState(t, states, Message)

	// 保持期内：心跳重播同一状态。
	clock = clock.Add(holdFor(Message) - time.Second)
	heartbeatTick()
	assertLastState(t, states, Message)

	// 瞬时状态到期且模型未运行：回到待机。
	clock = clock.Add(holdFor(Message))
	heartbeatTick()
	assertLastState(t, states, Idle)
	if got := currentForTest(); got != "" {
		t.Fatalf("到期后应清空当前状态，实际为 %q", got)
	}

	// 模型仍在推理：每次心跳顺延，运行时状态可跨过基础时长继续显示。
	Push(Thinking)
	running = true
	for i := 0; i < 4; i++ {
		clock = clock.Add(HeartbeatInterval)
		heartbeatTick()
	}
	assertLastState(t, states, Thinking)
	if got := currentForTest(); got != Thinking {
		t.Fatalf("模型运行期间应保持 thinking，实际为 %q", got)
	}

	// 心跳中断超过保持时长：即使此后模型才开始推理，也不复活旧状态。
	Push(Message)
	clock = clock.Add(holdFor(Message) + HeartbeatInterval)
	heartbeatTick()
	assertLastState(t, states, Idle)
	if got := currentForTest(); got != "" {
		t.Fatalf("过期状态不应被复活，实际为 %q", got)
	}

	// 新状态插播：立即覆盖旧状态。
	Push(Drawing)
	assertLastState(t, states, Drawing)

	// Clear 只结束匹配的状态，不误清后来插入的新状态。
	Clear(Thinking)
	assertLastState(t, states, Drawing)
	if got := currentForTest(); got != Drawing {
		t.Fatalf("Clear(thinking) 不应清掉 drawing，实际为 %q", got)
	}

	Clear(Drawing)
	assertLastState(t, states, Idle)
}

// TestStateHoldDurationsDiffer 瞬时状态与运行时状态的保持时长必须分开。
func TestStateHoldDurationsDiffer(t *testing.T) {
	if holdFor(Message) >= holdFor(Drawing) {
		t.Fatalf("发消息应比绘画更快收尾：message=%v drawing=%v", holdFor(Message), holdFor(Drawing))
	}
	if holdFor(Message) >= holdFor(Watching) {
		t.Fatalf("发消息应比看视频更快收尾：message=%v watching=%v", holdFor(Message), holdFor(Watching))
	}
}

func resetForTest() {
	stateMu.Lock()
	currentState = ""
	expiresAt = time.Time{}
	stateMu.Unlock()
}

func currentForTest() string {
	stateMu.Lock()
	defer stateMu.Unlock()
	return currentState
}

func assertLastState(t *testing.T, states []string, want string) {
	t.Helper()
	if len(states) == 0 {
		t.Fatalf("没有广播任何状态，期望 %q", want)
	}
	if got := states[len(states)-1]; got != want {
		t.Fatalf("最后广播的状态为 %q，期望 %q（完整序列 %v）", got, want, states)
	}
}
