package life

// plan_test.go 生活规划、纯空闲判定与 B 站逐条投递的回归用例。

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func resetState(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	// 测试默认放开发布开关；验证关闭态的用例自行覆写。
	previous := biliPublishAllowed
	biliPublishAllowed = func() bool { return true }
	t.Cleanup(func() { biliPublishAllowed = previous })
	mu.Lock()
	state = State{Version: 1}
	mu.Unlock()
}

// 规划归属决定谁开口：归属琉璃 → 月华喊琉璃；归属月华 → 琉璃喊月华。
func TestPlanPartiesMapping(t *testing.T) {
	cases := []struct {
		owner     string
		sender    string
		addressed string
	}{
		{agentinfo.PersonaCrystal, agentinfo.PersonaLunar, agentinfo.PersonaCrystal},
		{agentinfo.PersonaLunar, agentinfo.PersonaCrystal, agentinfo.PersonaLunar},
	}
	for _, tc := range cases {
		sender, addressed := planParties(tc.owner)
		if sender != tc.sender || addressed != tc.addressed {
			t.Fatalf("归属 %s 应以 %s 名义点名 %s，实际 %s → %s",
				tc.owner, tc.sender, tc.addressed, sender, addressed)
		}
	}
}

// 纯空闲判定按百分比抽样，且不调用任何模型：结果只影响「这轮做不做事」。
func TestSkipPlanningFollowsPercent(t *testing.T) {
	previous := lifeRandHook
	t.Cleanup(func() { lifeRandHook = previous })

	lifeRandHook = func(int) int { return 0 }
	if !skipPlanning() {
		t.Fatal("抽样落在 0 时应判定为纯空闲")
	}
	lifeRandHook = func(int) int { return pureIdlePercent - 1 }
	if !skipPlanning() {
		t.Fatalf("抽样落在阈值内（%d）应判定为纯空闲", pureIdlePercent-1)
	}
	lifeRandHook = func(int) int { return pureIdlePercent }
	if skipPlanning() {
		t.Fatalf("抽样等于阈值（%d）不应判定为纯空闲", pureIdlePercent)
	}
}

// 纯空闲活动从固定清单里挑，不会为空。
func TestIdleActivityFromList(t *testing.T) {
	previous := lifeRandHook
	t.Cleanup(func() { lifeRandHook = previous })

	for i := 0; i < len(idleActivities); i++ {
		index := i
		lifeRandHook = func(int) int { return index }
		if got := idleActivity(); got != idleActivities[index] {
			t.Fatalf("第 %d 个空闲活动应为 %q，实际 %q", index, idleActivities[index], got)
		}
	}
}

// 生活状态单行摘要：纯空闲只给活动与时间，规划给出类别与接手人格。
func TestStatusLineReportsActivity(t *testing.T) {
	resetState(t)
	if got := StatusLine(); got != "尚无生活记录" {
		t.Fatalf("没有记录时应给空态，实际 %q", got)
	}

	markIdle(time.Now(), "发呆")
	if got := StatusLine(); !strings.Contains(got, "发呆") {
		t.Fatalf("纯空闲状态应包含活动名，实际 %q", got)
	}

	markPlanned(time.Now(), agentinfo.PersonaLunar, planCategoryWatch, "琉璃，看段深海纪录片吧")
	got := StatusLine()
	if !strings.Contains(got, "看视频") {
		t.Fatalf("规划状态应包含类别标签，实际 %q", got)
	}
	if !strings.Contains(got, agentinfo.SpeakerLunar) {
		t.Fatalf("规划状态应包含接手人格，实际 %q", got)
	}
}

// 空闲阈值按注入的 Tick 间隔换算：15 分钟在 5Hz 下是 4500 格。
func TestIdleThresholdFollowsTickInterval(t *testing.T) {
	mu.Lock()
	previous := tickInterval
	previousThreshold := idleThreshold
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		tickInterval = previous
		idleThreshold = previousThreshold
		mu.Unlock()
	})

	SetTickInterval(200 * time.Millisecond)
	if got, want := IdleThreshold(), int(idleActivation/(200*time.Millisecond)); got != want {
		t.Fatalf("200ms 间隔下阈值应为 %d，实际 %d", want, got)
	}
	SetTickInterval(time.Second)
	if got, want := IdleThreshold(), 900; got != want {
		t.Fatalf("1s 间隔下阈值应为 %d，实际 %d", want, got)
	}
}

// 一次拉到多条 B 站消息时逐条投递，顺序不变，队列清空后不再投递。
func TestFillOneBiliMessageSequential(t *testing.T) {
	resetState(t)
	delivered := make([]string, 0, 2)
	previous := biliEnqueueHook
	biliEnqueueHook = func(message BiliMessage) bool {
		delivered = append(delivered, message.Body)
		return true
	}
	t.Cleanup(func() { biliEnqueueHook = previous })

	mu.Lock()
	state.BiliPending = []BiliMessage{
		{MessageID: "1", User: biliFallbackUser, Body: "第一条", Target: bilibili.ReplyTarget{Oid: "100"}},
		{MessageID: "2", User: biliFallbackUser, Body: "第二条", Target: bilibili.ReplyTarget{Oid: "101"}},
	}
	mu.Unlock()

	if !FillOneBiliMessage() {
		t.Fatal("队列非空时应投递一条")
	}
	if pending := pendingBiliCount(); pending != 1 {
		t.Fatalf("投递后应剩 1 条，实得 %d", pending)
	}
	if !FillOneBiliMessage() {
		t.Fatal("队列仍应投递第二条")
	}
	if pendingBiliCount() != 0 {
		t.Fatal("投递完两条后队列应清空")
	}
	if FillOneBiliMessage() {
		t.Fatal("队列为空时不应投递")
	}
	if len(delivered) != 2 || delivered[0] != "第一条" || delivered[1] != "第二条" {
		t.Fatalf("应按入队顺序逐条投递，实际 %v", delivered)
	}
}

// 投递失败时消息放回队首，不能丢。
func TestFillOneBiliMessageKeepsMessageOnFailure(t *testing.T) {
	resetState(t)
	previous := biliEnqueueHook
	biliEnqueueHook = func(BiliMessage) bool { return false }
	t.Cleanup(func() { biliEnqueueHook = previous })

	mu.Lock()
	state.BiliPending = []BiliMessage{{MessageID: "1", Body: "第一条", Target: bilibili.ReplyTarget{Oid: "100"}}}
	mu.Unlock()

	if FillOneBiliMessage() {
		t.Fatal("投递失败应返回 false")
	}
	if pending := pendingBiliCount(); pending != 1 {
		t.Fatalf("投递失败后消息应放回队列，实得 %d", pending)
	}
}
