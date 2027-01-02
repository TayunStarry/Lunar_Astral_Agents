//go:build windows

package desktoppet

// feeding_test.go 投喂告知月华：提示内容、飞行抵达后发送与不重复发送。

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestBuildFeedAgentPromptDescribesFoodAndOutcome(t *testing.T) {
	cake, _ := petstate.FoodByKind("cake")
	out := petstate.FeedOutcome{
		Food:          cake,
		ByPlayer:      true,
		SatietyBefore: 40,
		SatietyAfter:  75,
		MoodDelta:     10,
	}
	prompt := buildFeedAgentPrompt(" 子幽 ", out)
	for _, want := range []string{
		"桌宠投喂", "子幽刚才在小卖铺投喂月华吃了一份「蛋糕」", "月华已经吃下了",
		"饱食度 40→75", "心情+10", "月华自己的口吻", "不要复述", "不要机械报数值",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("投喂提示缺少 %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "琉璃") || strings.Contains(prompt, "[用户:") {
		t.Fatalf("投喂提示不应借琉璃名义或伪装成用户消息:\n%s", prompt)
	}

	drink, _ := petstate.FoodByKind("drink")
	drinkPrompt := buildFeedAgentPrompt("子幽", petstate.FeedOutcome{
		Food:          drink,
		ByPlayer:      true,
		SatietyBefore: 48,
		SatietyAfter:  60,
		MoodDelta:     5,
	})
	for _, want := range []string{"喝了一杯「饮料」", "月华已经喝下了", "喝到的「饮料」"} {
		if !strings.Contains(drinkPrompt, want) {
			t.Fatalf("饮品投喂提示缺少 %q:\n%s", want, drinkPrompt)
		}
	}

	overfullPrompt := buildFeedAgentPrompt("子幽", petstate.FeedOutcome{
		Food:          cake,
		ByPlayer:      true,
		SatietyBefore: 88,
		SatietyAfter:  100,
		MoodDelta:     -2,
		Overstuffed:   true,
	})
	for _, want := range []string{"饱食度 88→100", "心情-2", "有点吃撑了"} {
		if !strings.Contains(overfullPrompt, want) {
			t.Fatalf("吃撑投喂提示缺少 %q:\n%s", want, overfullPrompt)
		}
	}

	fallback := buildFeedAgentPrompt("   ", out)
	if !strings.Contains(fallback, "对方刚才在小卖铺投喂月华") {
		t.Fatalf("用户名空白时应回落到对方:\n%s", fallback)
	}
}

func TestFeedFlightNotifiesAgentWithFedFood(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	if _, err := petstate.Buy(now, "测试", "cake", 1); err != nil {
		t.Fatalf("购买蛋糕失败: %v", err)
	}
	oldName := userDisplayName
	userDisplayName = func() string { return "子幽" }
	t.Cleanup(func() { userDisplayName = oldName })
	oldSender := feedPromptSender
	messages := make(chan string, 2)
	feedPromptSender = func(prompt string) error {
		messages <- prompt
		return nil
	}
	t.Cleanup(func() { feedPromptSender = oldSender })

	pet := newFlightTestPet()
	startMS := now.UnixMilli()
	pet.feedFlight = &foodFlightState{kind: "cake", startMS: startMS, startX: 100, startY: 100}

	// 飞行途中不应提前告知月华已经吃到。
	pet.tickFeedFlight(now.Add(300*time.Millisecond), startMS+300)
	select {
	case prompt := <-messages:
		t.Fatalf("飞行途中不应发送投喂消息: %q", prompt)
	default:
	}

	// 抵达月华并结算成功后，应发送包含实际食物名的运行时提示。
	pet.tickFeedFlight(now.Add(shopFeedFlightMS*time.Millisecond), startMS+shopFeedFlightMS)
	select {
	case prompt := <-messages:
		for _, want := range []string{"子幽", "「蛋糕」", "吃了一份", "月华自己的口吻"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("抵达后的投喂提示缺少 %q:\n%s", want, prompt)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("抵达后应向月华发送投喂运行时消息")
	}

	// 再次节拍不应重复发送。
	pet.tickFeedFlight(now.Add(800*time.Millisecond), startMS+800)
	select {
	case prompt := <-messages:
		t.Fatalf("同一份投喂不应重复通知月华: %q", prompt)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestFeedFlightExpiredStockDoesNotNotifyAgent(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	if _, err := petstate.Buy(now, "测试", "burger", 1); err != nil {
		t.Fatalf("购买汉堡失败: %v", err)
	}
	oldSender := feedPromptSender
	messages := make(chan string, 1)
	feedPromptSender = func(prompt string) error {
		messages <- prompt
		return nil
	}
	t.Cleanup(func() { feedPromptSender = oldSender })

	pet := newFlightTestPet()
	startMS := now.UnixMilli()
	pet.feedFlight = &foodFlightState{kind: "burger", startMS: startMS, startX: 100, startY: 100}
	arrival := now.Add(petstate.InventoryShelfLife + time.Minute)
	pet.tickFeedFlight(arrival, startMS+shopFeedFlightMS)
	select {
	case prompt := <-messages:
		t.Fatalf("库存过期结算失败时不应通知月华: %q", prompt)
	case <-time.After(100 * time.Millisecond):
	}
}
