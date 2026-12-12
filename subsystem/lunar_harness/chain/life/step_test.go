package life

// step_test.go 生活空闲唤醒、状态摘要与 B 站逐条投递的回归用例。

import (
	"context"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func resetState(t *testing.T) {
	t.Helper()
	// 先把上一个用例的延迟落盘同步完成并作废定时器，再切换数据目录。
	flushEventState()
	testenv.Isolate(t)
	// 测试默认放开发布开关；验证关闭态的用例自行覆写。
	previous := biliPublishAllowed
	biliPublishAllowed = func() bool { return true }
	t.Cleanup(func() { biliPublishAllowed = previous })
	mu.Lock()
	state = State{Version: 1}
	eventStateDirty = false
	eventSaveScheduled = false
	eventSaveTimer = nil
	mu.Unlock()
}

// 空闲唤醒在两个人格之间交替，双方都有发起对话的机会。
func TestNextIdlePersonaAlternates(t *testing.T) {
	resetState(t)
	if got := nextIdlePersona(); got != agentinfo.PersonaLunar {
		t.Fatalf("首次应唤醒月华，实际 %s", got)
	}
	markWoke(time.Now(), agentinfo.PersonaLunar)
	if got := nextIdlePersona(); got != agentinfo.PersonaCrystal {
		t.Fatalf("月华之后应唤醒琉璃，实际 %s", got)
	}
	markWoke(time.Now(), agentinfo.PersonaCrystal)
	if got := nextIdlePersona(); got != agentinfo.PersonaLunar {
		t.Fatalf("琉璃之后应唤醒月华，实际 %s", got)
	}
}

// 生活状态单行摘要只报告最近一次空闲唤醒。
func TestStatusLineReportsWake(t *testing.T) {
	resetState(t)
	if got := StatusLine(); got != "尚无生活记录" {
		t.Fatalf("没有记录时应给空态，实际 %q", got)
	}
	markWoke(time.Now(), agentinfo.PersonaCrystal)
	got := StatusLine()
	if !strings.Contains(got, agentinfo.SpeakerCrystal) {
		t.Fatalf("状态应包含被唤醒人格，实际 %q", got)
	}
	if !strings.Contains(got, "刚刚") {
		t.Fatalf("刚唤醒时应显示「刚刚」，实际 %q", got)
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

// 生活 Tick 只做维护与唤醒，不生成任何聊天正文。
func TestStepWakesNextPersona(t *testing.T) {
	resetState(t)
	previousIdle := idleHook
	previousWish := wishStepHook
	previousMood := moodStepHook
	previousAffection := affectionStepHook
	previousPull := biliPullHook
	biliPublishAllowed = func() bool { return false }
	idleHook = nil
	wishStepHook = nil
	moodStepHook = nil
	affectionStepHook = nil
	biliPullHook = func(context.Context) int { return 0 }
	t.Cleanup(func() {
		idleHook = previousIdle
		wishStepHook = previousWish
		moodStepHook = previousMood
		affectionStepHook = previousAffection
		biliPullHook = previousPull
	})

	woken := make([]string, 0, 2)
	idleHook = func(persona string) { woken = append(woken, persona) }

	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if len(woken) != 2 || woken[0] != agentinfo.PersonaLunar || woken[1] != agentinfo.PersonaCrystal {
		t.Fatalf("应按月华 → 琉璃顺序唤醒，实际 %v", woken)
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
