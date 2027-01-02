package life

// petstate_bridge_test.go 生活事件类型化效果与统一桌宠状态的结算测试。

import (
	"context"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

func TestResolveEventEffectsRelativeTargets(t *testing.T) {
	effects := LifePlanner.EventEffects{
		Mood:    map[string]int{"self": 3, "other": 2, "lunar": 1, "crystal": -1},
		Satiety: map[string]int{"self": 5, "other": -2},
		Coins:   -6,
	}
	byLunar := resolveEventEffects(effects, petstate.PersonaLunar)
	if byLunar.Mood[petstate.PersonaLunar] != 4 || byLunar.Mood[petstate.PersonaCrystal] != 1 {
		t.Fatalf("月华为行动者时心情解析错误: %+v", byLunar.Mood)
	}
	if byLunar.Satiety[petstate.PersonaLunar] != 5 || byLunar.Satiety[petstate.PersonaCrystal] != -2 {
		t.Fatalf("月华为行动者时饱食度解析错误: %+v", byLunar.Satiety)
	}
	if byLunar.Coins != -6 {
		t.Fatalf("星月币效果不应随行动者改变: %d", byLunar.Coins)
	}

	byCrystal := resolveEventEffects(effects, petstate.PersonaCrystal)
	if byCrystal.Mood[petstate.PersonaCrystal] != 2 || byCrystal.Mood[petstate.PersonaLunar] != 3 {
		t.Fatalf("琉璃为行动者时相对目标应互换: %+v", byCrystal.Mood)
	}
	if byCrystal.Satiety[petstate.PersonaCrystal] != 5 || byCrystal.Satiety[petstate.PersonaLunar] != -2 {
		t.Fatalf("琉璃为行动者时饱食度相对目标应互换: %+v", byCrystal.Satiety)
	}
}

func TestOptionAvailableGuards(t *testing.T) {
	snap := petstate.Status{
		Coins:   5,
		Satiety: map[string]int{petstate.PersonaLunar: 40, petstate.PersonaCrystal: 90},
	}
	spend := LifePlanner.EventOption{Guard: &LifePlanner.EventGuard{MinCoins: 6}}
	if optionAvailable(spend, petstate.PersonaLunar, snap) {
		t.Fatal("余额 5 不应满足 min_coins=6")
	}
	spend.Guard.MinCoins = 5
	if !optionAvailable(spend, petstate.PersonaLunar, snap) {
		t.Fatal("余额 5 应满足 min_coins=5")
	}
	hungry := LifePlanner.EventOption{Guard: &LifePlanner.EventGuard{MinSatietySelf: 50}}
	if optionAvailable(hungry, petstate.PersonaLunar, snap) {
		t.Fatal("饱食度 40 不应满足 min_satiety_self=50")
	}
	if !optionAvailable(hungry, petstate.PersonaCrystal, snap) {
		t.Fatal("琉璃饱食度 90 应满足 min_satiety_self=50")
	}
	if !optionAvailable(LifePlanner.EventOption{}, petstate.PersonaLunar, snap) {
		t.Fatal("无门槛选项应始终可用")
	}
}

func TestApplyResolvedEffectsClampsAndProducesNudge(t *testing.T) {
	resetState(t)
	moodDelta, satietyDelta, coinsDelta, nudges := applyResolvedEffects("测试事件", resolvedEffects{
		Mood:    map[string]int{petstate.PersonaLunar: 10, petstate.PersonaCrystal: -20},
		Satiety: map[string]int{petstate.PersonaLunar: -100},
		Coins:   2000,
	})
	if moodDelta[petstate.PersonaLunar] != 10 || moodDelta[petstate.PersonaCrystal] != -20 {
		t.Fatalf("心情实际变化记录错误: %+v", moodDelta)
	}
	if satietyDelta[petstate.PersonaLunar] != -70 {
		t.Fatalf("饱食度应从 70 夹到 0，实际变化 %d", satietyDelta[petstate.PersonaLunar])
	}
	if coinsDelta != 999-petstate.InitialCoins {
		t.Fatalf("星月币应夹到上限 %d，实际变化 %d", petstate.CoinsMax, coinsDelta)
	}
	if len(nudges) != 2 {
		t.Fatalf("应有两条情绪标签推动: %+v", nudges)
	}
	if nudges[0].Persona != petstate.PersonaLunar || nudges[0].Label != "开心" {
		t.Fatalf("正向大额变化应推动「开心」: %+v", nudges[0])
	}
	if nudges[1].Persona != petstate.PersonaCrystal || nudges[1].Label != "伤心" {
		t.Fatalf("负向大额变化应推动「伤心」: %+v", nudges[1])
	}

	// 已到上限后的正向效果实际变化为 0，不应再产生情绪推动。
	petstate.AdjustMood(petstate.PersonaLunar, 100, "test") // 心情夹到上限 100
	moodDelta, _, coinsDelta, nudges = applyResolvedEffects("再次测试", resolvedEffects{
		Mood:  map[string]int{petstate.PersonaLunar: 5},
		Coins: 10,
	})
	if len(moodDelta) != 0 || coinsDelta != 0 || len(nudges) != 0 {
		t.Fatalf("到上限后不应记录虚假变化: mood=%+v coins=%d nudges=%+v", moodDelta, coinsDelta, nudges)
	}
}

func TestApplyPetStateStepEnsuresDailyAllowance(t *testing.T) {
	resetState(t)
	petstate.AddCoins(-100, "test") // 初始 120 → 20，低于 99
	if err := applyPetStateStep(context.Background()); err != nil {
		t.Fatalf("统一状态日检不应报错: %v", err)
	}
	if coins := petstate.Snapshot(time.Now()).Coins; coins != 20+petstate.DailyAllowanceAmount {
		t.Fatalf("日检后余额应为 %d，实际 %d", 20+petstate.DailyAllowanceAmount, coins)
	}
	if err := applyPetStateStep(context.Background()); err != nil {
		t.Fatalf("统一状态日检不应报错: %v", err)
	}
	if coins := petstate.Snapshot(time.Now()).Coins; coins != 20+petstate.DailyAllowanceAmount {
		t.Fatalf("同一自然日不应重复补贴，实际 %d", coins)
	}
}
