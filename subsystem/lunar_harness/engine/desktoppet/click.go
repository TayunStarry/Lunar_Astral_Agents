package desktoppet

// click.go 摸摸头互动逻辑：每次点击都抽取一个亲近动作并直接 100% 透传给月华。
//
// 透传内容不是琉璃名义的发言，而是「用户隔着桌宠做了什么」的运行时上下文：
// 只进入月华的模型上下文（不录入前端记录、不广播、不写记忆），由月华直接
// 回应界面外的用户。一轮应答只触发一次由 persona 层的入队闸门保证：
// 月华回应前重复点击不会再触发第二次入队。
//
// 同一次互动只抽取一个动作，桌宠本体标签与写给月华的提示共用该动作，
// 避免「显示摸头、消息却是捏脸」的不一致。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

// petInteraction 一条拟人化的亲近动作描述（单次 / 连续互动两种措辞）。
type petInteraction struct {
	label  string
	single string
	multi  string
	// moodGain 该次触摸对应增加的小额心情值（1-5）。
	moodGain int
}

// petInteractions 可随机挑选的亲近互动动作；不同动作对应 1-5 的小额心情恢复额度。
var petInteractions = []petInteraction{
	{label: "摸摸头", single: "轻轻摸了摸月华的头", multi: "又摸了摸月华的头，还顺手揉了揉", moodGain: 3},
	{label: "捏捏脸", single: "轻轻捏了捏月华的脸颊", multi: "又捏了捏月华的脸颊，还轻轻晃了晃", moodGain: 2},
	{label: "牵牵手", single: "伸手牵住了月华的手", multi: "又牵了牵月华的手，还轻轻晃了晃", moodGain: 4},
	{label: "撩头发", single: "抬手帮月华把额前的碎发撩到了耳后", multi: "又帮月华理了理额前被撩乱的碎发", moodGain: 2},
	{label: "碰碰肩", single: "用指尖轻轻碰了碰月华的肩头", multi: "又轻轻碰了碰月华的肩头", moodGain: 1},
	{label: "抱一下", single: "张开手轻轻抱了抱月华", multi: "又抱了抱月华，还轻轻拍了拍背", moodGain: 5},
}

// pickPetInteraction 随机挑选一条亲近动作。
func pickPetInteraction(rng petRNG) petInteraction {
	if len(petInteractions) == 0 {
		return petInteraction{}
	}
	return petInteractions[rng.Intn(len(petInteractions))]
}

// clickOutcome 一次点击的结果。
type clickOutcome struct {
	// Streak 连续点击累计次数（含本次）。
	Streak int
	// IntervalMS 与上一次点击的间隔毫秒（单次点击时为表示窗口外的哨兵值）。
	IntervalMS int64
	// Label 桌宠本体本次显示的互动标签（与 Action 一一对应）。
	Label string
	// Action 本次抽取到的亲近动作，供消息与展示共用。
	Action petInteraction
	// Content 透传给月华的运行时互动提示（每次点击都有）。
	Content string
	// MoodGain 本次触摸对应的小额心情值增量（1-5）。
	MoodGain int
}

// displayLabel 返回桌宠本体应显示的互动标签。
func (o clickOutcome) displayLabel() string {
	if label := strings.TrimSpace(o.Action.label); label != "" {
		return label
	}
	return "拍拍"
}

// applyTouchMood 按触摸动作类型给月华增加 1-5 点心情值，返回实际生效增量与即时反馈文案。
// 心情已达上限时增量为 0，反馈文案改为「心情已满」而不是显示虚假的数值变化。
func applyTouchMood(outcome clickOutcome) (applied int, feedbackLabel string) {
	gain := outcome.MoodGain
	if gain <= 0 {
		gain = outcome.Action.moodGain
	}
	applied = petstate.AdjustMood(petstate.PersonaLunar, gain, "桌面触摸："+outcome.displayLabel())
	return applied, touchFeedbackLabel(outcome.displayLabel(), applied)
}

// touchFeedbackLabel 生成触摸后的桌宠标签：动作名 + 实际心情变化。
func touchFeedbackLabel(actionLabel string, moodDelta int) string {
	label := strings.TrimSpace(actionLabel)
	if label == "" {
		label = "拍拍"
	}
	if moodDelta > 0 {
		return fmt.Sprintf("%s · 心情+%d", label, moodDelta)
	}
	return label + " · 心情已满"
}

// clickTracker 点击互动状态机（纯逻辑）。
type clickTracker struct {
	cfg         petConfig
	rng         petRNG
	lastClickMS int64
	hasLast     bool
	streak      int
}

// newClickTracker 创建点击追踪器。
func newClickTracker(cfg petConfig, rng petRNG) *clickTracker {
	cfg.normalize()
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	return &clickTracker{cfg: cfg, rng: rng}
}

// OnClick 处理一次点击：100% 透传，连续点击只影响动作措辞。
func (c *clickTracker) OnClick(nowMS int64) clickOutcome {
	intervalMS := c.cfg.clickStreakWindowMS + 1
	if c.hasLast && nowMS >= c.lastClickMS && nowMS-c.lastClickMS <= c.cfg.clickStreakWindowMS {
		intervalMS = nowMS - c.lastClickMS
		c.streak++
	} else {
		c.streak = 1
	}
	c.lastClickMS = nowMS
	c.hasLast = true

	action := pickPetInteraction(c.rng)
	outcome := clickOutcome{
		Streak:     c.streak,
		IntervalMS: intervalMS,
		Label:      action.label,
		Action:     action,
		MoodGain:   action.moodGain,
	}
	if outcome.MoodGain < 1 {
		outcome.MoodGain = 1
	}
	if outcome.MoodGain > 5 {
		outcome.MoodGain = 5
	}
	outcome.Content = buildClickMessage(c.streak, action, userDisplayName())
	return outcome
}

// buildClickMessage 生成给月华的运行时互动提示：点明用户隔着桌宠做了什么，
// 让月华直接回应用户（不出现毫秒、不做按钮点击式汇报，也不带说话人前缀）。
func buildClickMessage(streak int, action petInteraction, userName string) string {
	name := strings.TrimSpace(userName)
	if name == "" {
		name = "对方"
	}
	var desc string
	if streak <= 1 {
		desc = fmt.Sprintf("%s刚才隔着桌宠%s", name, action.single)
	} else {
		desc = fmt.Sprintf("%s刚才%s", name, action.multi)
	}
	return "## 桌面互动\n（这是用户隔着桌宠做出的亲近动作，不是一条文字消息：" + desc +
		"。请以月华自己的口吻直接回应" + name + "一句，不要复述这条提示。）"
}
