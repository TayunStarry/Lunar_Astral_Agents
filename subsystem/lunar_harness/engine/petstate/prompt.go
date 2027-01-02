package petstate

// prompt.go 统一状态 → 运行时提示词引导。
//
// 月华与琉璃的行为与发言规划必须基于同一份状态：剩余星月币、当前心情值与
// 饱食度、对当前对话者的态度。这里输出的文本块直接注入运行时全局消息。

import (
	"fmt"
	"strings"
	"time"
)

// PersonaName 返回人格标识对应的展示名。
func PersonaName(persona string) string {
	switch persona {
	case PersonaLunar:
		return LunarName
	case PersonaCrystal:
		return CrystalName
	default:
		return persona
	}
}

// WealthBand 把星月币余额映射为状态标签与行为 / 语气指引。
func WealthBand(coins int) (label, guide string) {
	switch {
	case coins < 30:
		return "见底", "手头非常紧，几乎不敢花钱，会惦记小卖铺里的便宜食物，也不好意思请客"
	case coins < DailyAllowanceThreshold:
		return "拮据", "余额不多了，花钱前会认真掂量，只买真正需要的东西"
	case coins < 200:
		return "够用", "余额够日常开销，不会为几枚星月币发愁，也不会大手大脚"
	case coins < 500:
		return "宽裕", "手头宽裕，偶尔愿意犒劳自己、请对方吃点小零食"
	default:
		return "富足", "很富裕，对钱很从容，会大方地和对方分享，但依然珍惜创作换来的星月币"
	}
}

// MoodBand 把心情值映射为状态标签与语气指引。
func MoodBand(mood int) (label, guide string) {
	switch {
	case mood < 20:
		return "很低落", "情绪跌到谷底，说话提不起劲、句子偏短，容易流露委屈和疲惫"
	case mood < 40:
		return "不太好", "心情偏低，语气有些闷，容易烦躁或敷衍，不太想接玩笑"
	case mood < 60:
		return "平静", "心情平平，语气自然克制，不刻意热情也不冷淡"
	case mood < 80:
		return "不错", "心情不错，语气轻快，愿意多聊两句、分享小开心"
	default:
		return "雀跃", "心情非常好，语气活泼热络，很有活力，会主动关心对方"
	}
}

// SatietyBand 把饱食度映射为状态标签与行为指引。
func SatietyBand(satiety int) (label, guide string) {
	switch {
	case satiety < StarvingThreshold:
		return "很饿", "肚子很饿，注意力容易被吃的吸引，会直白地惦记食物或向对方要吃的"
	case satiety < HungryThreshold:
		return "有点饿", "有点饿，会想着去小卖铺买点东西吃，聊到食物会更上心"
	case satiety <= ComfortableMaxSatiety:
		return "不饿不撑", "饱腹感刚刚好，不急着吃东西，状态舒服"
	case satiety <= OverfullThreshold:
		return "有点饱", "有点饱，对食物没什么兴趣，可能会摆摆手拒绝再吃"
	default:
		return "吃撑了", "吃得太撑了，肚子胀得难受，会嘟囔吃撑了、不想再吃任何东西"
	}
}

// AttitudeGuide 把对某人的态度标签映射为相处方式指引。
func AttitudeGuide(label string) string {
	switch label {
	case "很喜欢":
		return "非常喜欢对方，信任又亲近，语气柔软、愿意撒娇和分享心事"
	case "喜欢":
		return "对对方有好感，愿意亲近，说话更温和、更顾及对方的感受"
	case "疏离":
		return "对对方有些疏远，保持礼貌但话不多，不主动分享心事"
	case "讨厌":
		return "对对方心里有抵触，语气偏冷、容易不耐烦，会保持距离"
	case "平淡", "":
		return "对对方是平常自然的相处分寸，客气、友好但不过分热络"
	default:
		return "对对方的态度是「" + label + "」，说话方式要与之相符"
	}
}

// guidanceMealLimit 运行时引导里最多展示的最近进食条数。
const guidanceMealLimit = 3

// mealTimeText 把进食时间格式化为相对今天 / 昨天的可读时间。
func mealTimeText(atMS int64, now time.Time) string {
	if atMS <= 0 {
		return "时间未知"
	}
	at := time.UnixMilli(atMS)
	if loc := now.Location(); loc != nil {
		at = at.In(loc)
	}
	nowYear, nowMonth, nowDay := now.Date()
	atYear, atMonth, atDay := at.Date()
	if nowYear == atYear && nowMonth == atMonth && nowDay == atDay {
		return "今天 " + at.Format("15:04")
	}
	yesterday := now.AddDate(0, 0, -1)
	yYear, yMonth, yDay := yesterday.Date()
	if yYear == atYear && yMonth == atMonth && yDay == atDay {
		return "昨天 " + at.Format("15:04")
	}
	return at.Format("01-02 15:04")
}

// formatMealLine 把一条最近进食记录渲染成运行时上下文里的单行事实。
func formatMealLine(meal MealRecord, now time.Time) string {
	label := strings.TrimSpace(meal.Label)
	if label == "" {
		label = strings.TrimSpace(meal.Kind)
	}
	if label == "" {
		label = "食物"
	}
	var b strings.Builder
	b.WriteString(mealTimeText(meal.At, now))
	b.WriteString("：")
	switch strings.TrimSpace(meal.Source) {
	case MealSourcePlayerFeed:
		b.WriteString("用户投喂了「" + label + "」")
	case MealSourceInventory:
		b.WriteString("自己从库存拿了「" + label + "」吃")
	case MealSourceSelfBuy:
		b.WriteString("自己在小卖铺买了「" + label + "」吃")
	default:
		b.WriteString("吃了「" + label + "」")
	}
	details := []string{fmt.Sprintf("饱食度 %d→%d", meal.SatietyBefore, meal.SatietyAfter)}
	if meal.MoodDelta > 0 {
		details = append(details, fmt.Sprintf("心情+%d", meal.MoodDelta))
	} else if meal.MoodDelta < 0 {
		details = append(details, fmt.Sprintf("心情%d", meal.MoodDelta))
	}
	if meal.Overstuffed {
		details = append(details, "吃撑了")
	}
	b.WriteString("（")
	b.WriteString(strings.Join(details, "，"))
	b.WriteString("）")
	return b.String()
}

// RuntimeGuidance 生成当前统一状态的运行时提示词引导块。
//
// partner 为当前对话对象名；attitudeLabel 为对当前对话对象的态度标签
// （空字符串表示尚未形成明确倾向）。
func RuntimeGuidance(persona, partner, attitudeLabel string, now time.Time) string {
	snap := Snapshot(now)
	if partner == "" {
		partner = "对方"
	}
	coins := snap.Coins
	satiety := snap.SatietyOf(persona)
	mood := snap.MoodOf(persona)
	wealthLabel, wealthGuide := WealthBand(coins)
	moodLabel, moodGuide := MoodBand(mood)
	satietyLabel, satietyGuide := SatietyBand(satiety)

	var b strings.Builder
	fmt.Fprintf(&b, "## 当前生活状态（%s的实时状态，行为与发言必须与此保持一致）\n", PersonaName(persona))
	fmt.Fprintf(&b, "- 星月币：%d / %d（%s）——%s。\n", coins, CoinsMax, wealthLabel, wealthGuide)
	fmt.Fprintf(&b, "- 心情值：%d / %d（%s）——%s。\n", mood, MoodMax, moodLabel, moodGuide)
	fmt.Fprintf(&b, "- 饱食度：%d / %d（%s）——%s。\n", satiety, SatietyMax, satietyLabel, satietyGuide)
	if meals := snap.MealsOf(persona); len(meals) > 0 {
		if len(meals) > guidanceMealLimit {
			meals = meals[:guidanceMealLimit]
		}
		b.WriteString("- 最近进食（你实际吃过的食物，聊到食物或别人问起时以此为准）：\n")
		for _, meal := range meals {
			b.WriteString("  - ")
			b.WriteString(formatMealLine(meal, now))
			b.WriteString("。\n")
		}
	}
	if partner == PersonaName(persona) {
		fmt.Fprintf(&b, "- 对话对象：%s（你自己）。\n", partner)
	} else if partner == LunarName || partner == CrystalName {
		// 月华与琉璃是熟悉的同住搭档，不套用人类态度标签。
		fmt.Fprintf(&b, "- 对 %s 的态度：同住的熟悉搭档——相处自然默契，会互相照应，语气熟稔。\n", partner)
	} else {
		attitude := strings.TrimSpace(attitudeLabel)
		display := attitude
		if display == "" {
			display = "尚未明确"
		}
		fmt.Fprintf(&b, "- 对「%s」的态度：%s——%s。\n", partner, display, AttitudeGuide(attitude))
	}
	b.WriteString("请把这些状态自然融进你的语气、内容与行动规划：余额多少会影响你对花费和请客的态度，")
	b.WriteString("心情值决定你的情绪底色，饱食度会影响你对食物的反应，对对话者的态度决定你的亲近程度。")
	b.WriteString("最近进食记录只说明你实际吃过什么，不要编造记录之外的食物，也不要把很久以前吃的东西说成刚刚吃的。")
	b.WriteString("状态变化后说话方式也要随之改变；不要凭空声称自己很有钱、很饱、很开心或很喜欢对方，也不要机械报数。")
	return b.String()
}
