package desktoppet

// click.go 摸摸头互动逻辑：单次点击按基础概率，连续点击按次数与间隔递进提升概率。
//
// 命中后不是用户口吻的透传，而是以琉璃身份写给月华的内部互动提示（不录入正常
// 聊天上下文、不广播）：随机挑选摸头 / 捏脸 / 牵手 / 撩头发等拟人化小动作，让月华
// 自然地做出反应。同一次互动只抽取一个动作，桌宠本体标签与写给月华的提示共用该
// 动作，避免「显示摸头、消息却是捏脸」的不一致。

import (
	"fmt"
	"strings"
)

// petInteraction 一条拟人化的亲近动作描述（单次 / 连续互动两种措辞）。
type petInteraction struct {
	label  string
	single string
	multi  string
}

// petInteractions 可随机挑选的亲近互动动作。
var petInteractions = []petInteraction{
	{label: "摸摸头", single: "轻轻摸了摸月华的头", multi: "又摸了摸月华的头，还顺手揉了揉"},
	{label: "捏捏脸", single: "轻轻捏了捏月华的脸颊", multi: "又捏了捏月华的脸颊，还轻轻晃了晃"},
	{label: "牵牵手", single: "伸手牵住了月华的手", multi: "又牵了牵月华的手，还轻轻晃了晃"},
	{label: "撩头发", single: "抬手帮月华把额前的碎发撩到了耳后", multi: "又帮月华理了理额前被撩乱的碎发"},
	{label: "碰碰肩", single: "用指尖轻轻碰了碰月华的肩头", multi: "又轻轻碰了碰月华的肩头"},
	{label: "抱一下", single: "张开手轻轻抱了抱月华", multi: "又抱了抱月华，还轻轻拍了拍背"},
}

// pickPetInteraction 随机挑选一条亲近动作。
func pickPetInteraction(rng petRNG) petInteraction {
	if len(petInteractions) == 0 {
		return petInteraction{}
	}
	return petInteractions[rng.Intn(len(petInteractions))]
}

// clickOutcome 一次点击的判定结果。
type clickOutcome struct {
	// Streak 连续点击累计次数（含本次）。
	Streak int
	// IntervalMS 与上一次点击的间隔毫秒（单次点击时为表示窗口外的哨兵值）。
	IntervalMS int64
	// Chance 本次透传概率。
	Chance float64
	// Label 桌宠本体本次显示的互动标签（与 Action 一一对应）。
	Label string
	// Action 本次抽取到的亲近动作，供消息与展示共用。
	Action petInteraction
	// Send 是否透传消息。
	Send bool
	// Content 透传内容（Send 为 true 时以琉璃身份写给月华）。
	Content string
}

// displayLabel 返回桌宠本体应显示的互动标签。
func (o clickOutcome) displayLabel() string {
	if label := strings.TrimSpace(o.Action.label); label != "" {
		return label
	}
	return "拍拍"
}

// clickTracker 点击互动状态机（纯逻辑）。
type clickTracker struct {
	cfg         petConfig
	rng         petRNG
	lastClickMS int64
	hasLast     bool
	streak      int
	lastSendMS  int64
	hasSent     bool
}

// newClickTracker 创建点击追踪器。
func newClickTracker(cfg petConfig, rng petRNG) *clickTracker {
	cfg.normalize()
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	return &clickTracker{cfg: cfg, rng: rng}
}

// chanceFor 计算在累计次数与点击间隔下的透传概率。
func (c *clickTracker) chanceFor(streak int, intervalMS int64) float64 {
	chance := c.cfg.clickBaseChance
	if streak >= 2 {
		// 累计点击次数越高，递进概率越高。
		chance += float64(streak-1) * c.cfg.clickPerClickBonus
		// 点击间隔越短，额外提升越多。
		window := float64(c.cfg.clickStreakWindowMS)
		speed := 0.0
		if window > 0 && intervalMS < c.cfg.clickStreakWindowMS {
			speed = 1 - float64(intervalMS)/window
		}
		if speed < 0 {
			speed = 0
		}
		if speed > 1 {
			speed = 1
		}
		chance += speed * c.cfg.clickFastBonus
	}
	if chance > c.cfg.clickMaxChance {
		chance = c.cfg.clickMaxChance
	}
	if chance < 0 {
		chance = 0
	}
	return chance
}

// OnClick 处理一次摸摸头互动并返回判定结果。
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
	chance := c.chanceFor(c.streak, intervalMS)
	outcome := clickOutcome{
		Streak:     c.streak,
		IntervalMS: intervalMS,
		Chance:     chance,
		Label:      action.label,
		Action:     action,
	}
	if c.rng.Float64() >= chance {
		return outcome
	}
	// 低打扰保护：成功触发后的冷却期内不再重复打扰月华。
	if c.hasSent && nowMS-c.lastSendMS < c.cfg.clickSendCooldownMS {
		return outcome
	}
	c.lastSendMS = nowMS
	c.hasSent = true
	outcome.Send = true
	outcome.Content = buildClickMessage(c.streak, action, userDisplayName())
	return outcome
}

// buildClickMessage 生成以琉璃身份写给月华的互动提示（不出现毫秒、不做按钮点击式汇报）。
func buildClickMessage(streak int, action petInteraction, userName string) string {
	name := strings.TrimSpace(userName)
	if name == "" {
		name = "对方"
	}
	if streak <= 1 {
		return fmt.Sprintf("琉璃：%s刚才%s，月华你给出一点自然的回应吧～", name, action.single)
	}
	return fmt.Sprintf("琉璃：%s刚才%s，看起来很喜欢和你亲近呢，月华你也自然回应一下吧～", name, action.multi)
}
