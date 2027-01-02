package life

// petstate_bridge.go 生活事件与统一桌宠状态的结算桥接。
//
// 旧版用关键词猜测事件会加什么数值；现在数值完全来自分支模板里被选中的行动：
// 按 self/other/lunar/crystal 解析到具体人格，再调用 petstate 的统一状态接口
// 真实结算并返回实际生效的变化量，供账本记录。固定维护步骤负责每日自然日检测。

import (
	"context"
	"math"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// resolvedEffects 已按实际行动者解析成具体人格标识的数值效果。
type resolvedEffects struct {
	// Mood 人格标识 → 心情值变化
	Mood map[string]int
	// Satiety 人格标识 → 饱食度变化
	Satiety map[string]int
	// Coins 共享星月币变化
	Coins int
}

// moodNudgeCall 一次待执行的情绪标签推动（在释放 life 锁后调用，避免嵌套锁）。
type moodNudgeCall struct {
	Persona  string
	Label    string
	Strength float64
	Reason   string
}

// resolveEffectTarget 把模板里的相对目标解析成具体人格标识。
func resolveEffectTarget(target, actor string) string {
	switch target {
	case LifePlanner.TargetSelf:
		return actor
	case LifePlanner.TargetOther:
		return otherPersonaID(actor)
	case LifePlanner.TargetLunar, "月华":
		return petstate.PersonaLunar
	case LifePlanner.TargetCrystal, "琉璃":
		return petstate.PersonaCrystal
	default:
		return ""
	}
}

// resolveEventEffects 把一次行动的类型化效果解析到具体人格。
func resolveEventEffects(effects LifePlanner.EventEffects, actor string) resolvedEffects {
	out := resolvedEffects{
		Mood:    make(map[string]int),
		Satiety: make(map[string]int),
		Coins:   effects.Coins,
	}
	for target, delta := range effects.Mood {
		if persona := resolveEffectTarget(target, actor); persona != "" && delta != 0 {
			out.Mood[persona] += delta
		}
	}
	for target, delta := range effects.Satiety {
		if persona := resolveEffectTarget(target, actor); persona != "" && delta != 0 {
			out.Satiety[persona] += delta
		}
	}
	return out
}

// optionAvailable 判断行动选项在当前行动者状态下是否满足前置条件。
func optionAvailable(opt LifePlanner.EventOption, actor string, snap petstate.Status) bool {
	if opt.Guard == nil {
		return true
	}
	if opt.Guard.MinCoins > 0 && snap.Coins < opt.Guard.MinCoins {
		return false
	}
	if opt.Guard.MinSatietySelf > 0 && snap.SatietyOf(actor) < opt.Guard.MinSatietySelf {
		return false
	}
	return true
}

// applyResolvedEffects 把解析后的类型化效果写入统一状态，返回实际生效的变化量。
func applyResolvedEffects(reason string, effects resolvedEffects) (moodApplied, satietyApplied map[string]int, coinsApplied int, nudges []moodNudgeCall) {
	moodApplied = make(map[string]int)
	satietyApplied = make(map[string]int)
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		if delta := effects.Mood[persona]; delta != 0 {
			applied := petstate.AdjustMood(persona, delta, reason)
			if applied != 0 {
				moodApplied[persona] = applied
				if call, ok := moodNudgeForDelta(persona, applied, reason); ok {
					nudges = append(nudges, call)
				}
			}
		}
	}
	for _, persona := range []string{petstate.PersonaLunar, petstate.PersonaCrystal} {
		if delta := effects.Satiety[persona]; delta != 0 {
			if applied := petstate.AdjustSatiety(persona, delta); applied != 0 {
				satietyApplied[persona] = applied
			}
		}
	}
	if effects.Coins != 0 {
		coinsApplied = petstate.AddCoins(effects.Coins, reason)
	}
	return moodApplied, satietyApplied, coinsApplied, nudges
}

// moodNudgeForDelta 把数值心情变化翻译成一次克制的情绪标签推动。
func moodNudgeForDelta(persona string, delta int, reason string) (moodNudgeCall, bool) {
	if delta == 0 {
		return moodNudgeCall{}, false
	}
	abs := delta
	if abs < 0 {
		abs = -abs
	}
	label := "满足"
	if delta < 0 {
		label = "失望"
	}
	if abs >= 8 {
		if delta > 0 {
			label = "开心"
		} else {
			label = "伤心"
		}
	}
	strength := 0.06 + float64(abs)*0.02
	if strength > 0.35 {
		strength = 0.35
	}
	// 保留两位小数，避免浮点尾数写进日志与状态原因。
	strength = math.Round(strength*100) / 100
	if !emotion.IsMoodLabel(label) {
		return moodNudgeCall{}, false
	}
	return moodNudgeCall{Persona: persona, Label: label, Strength: strength, Reason: reason}, true
}

// applyPetStateStep 固定步骤：统一状态自然日检测（余额补贴 + 过期库存清理）。
func applyPetStateStep(_ context.Context) error {
	petstate.EnsureDaily(time.Now())
	return nil
}
