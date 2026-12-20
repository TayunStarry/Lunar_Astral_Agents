package desktoppet

// config.go 桌宠行为参数集中定义。
//
// 所有概率、时间窗口与速度都在这里作为唯一事实来源；窗口层与纯逻辑层共用同一份
// 配置，不再把常量散落在动画、行为与窗口文件里。测试可以直接构造配置覆盖字段。

import "math/rand"

// petRNG 行为逻辑使用的随机源接口（*rand.Rand 与测试桩都满足）。
type petRNG interface {
	Float64() float64
	Intn(n int) int
	Int63n(n int64) int64
}

// newPetRNG 以指定种子创建可复现的随机源。
func newPetRNG(seed int64) *rand.Rand {
	if seed == 0 {
		seed = 0x5A17C0DE
	}
	return rand.New(rand.NewSource(seed))
}

// petConfig 桌宠全部可调参数。
//
// 节奏设计（默认值下的目标活动预算）：
//   - 固定停留约 30-50 秒后进行一次移动判定，每次移动仅占数秒；
//   - 环视平均约 1.5 分钟一次、每次 1.8-3.0 秒（占空闲时间约 3%），并有 18-32 秒冷却防止连续触发；
//   - 按键展示基础强度约 0.6 次/分钟，结束冷却 5-9 分钟，实际约 8-9 分钟一次，低打扰；
//   - 待机小动作每 45-90 秒掷点一次，命中后只短暂展示 2.2-3.8 秒；
//   - 移动、环视、按键展示三者状态互斥，由状态机统一进入 / 离开清理。
type petConfig struct {
	// ==== 固定停留：独立概率掷点 ====
	// rollIntervalMS 固定停留阶段的概率掷点间隔（毫秒）。
	rollIntervalMS int64
	// lookAroundPerMinute 环视的基础触发强度（次/分钟，按掷点间隔折算为每次掷点概率）。
	// 实际频率还会受 lookAround 持续时长与冷却下限约束。
	lookAroundPerMinute float64
	// lookAroundMinMS / lookAroundMaxMS 单次环视持续时长。
	lookAroundMinMS int64
	lookAroundMaxMS int64
	// lookAroundStepMS 环视过程中切换朝向的间隔。
	lookAroundStepMS int64
	// lookAroundCooldownMinMS / lookAroundCooldownMaxMS 环视结束后的冷却区间，
	// 避免刚看完就又立刻环视，让朝向变化更像自然观察而不是频繁抖动。
	lookAroundCooldownMinMS int64
	lookAroundCooldownMaxMS int64
	// keyEchoPerMinute 用户按键内容展示的基础触发强度（次/分钟，与环视相互独立）。
	keyEchoPerMinute float64
	// keyEchoCooldownMinMS / keyEchoCooldownMaxMS 按键展示结束后的冷却。
	keyEchoCooldownMinMS int64
	keyEchoCooldownMaxMS int64
	// keyEchoDailyCap 按键展示每日上限；0 表示不限制（由展示窗口与冷却控制频率）。
	keyEchoDailyCap int
	// keyEchoWindowMinMS / keyEchoWindowMaxMS 单次按键展示窗口时长。
	keyEchoWindowMinMS int64
	keyEchoWindowMaxMS int64

	// ==== 移动触发：二选一概率 ====
	// moveIntervalMinMS / moveIntervalMaxMS 固定停留后到下一次移动触发的时间区间。
	moveIntervalMinMS int64
	moveIntervalMaxMS int64
	// randomPointChance 移动判定选择「随机可视坐标点」的概率；其余进入鼠标追踪。
	randomPointChance float64
	// moveMarginPX 随机目标点与工作区边缘的最小间距。
	moveMarginPX float64
	// minMoveDistanceFactor 随机目标点与当前位置的最小距离（乘以桌宠边长）。
	minMoveDistanceFactor float64
	// walkSpeedPx 自由移动 / 追踪物品时的移动速度（像素/秒）。
	walkSpeedPx float64
	// followSpeedPx 鼠标追踪移动速度（像素/秒）。
	followSpeedPx float64
	// followMinMS / followMaxMS 单次鼠标追踪的时长区间。
	followMinMS int64
	followMaxMS int64
	// followStopMinPX / followStopMaxPX 鼠标追踪停止带；均为 0 时按桌宠尺寸自适应。
	followStopMinPX float64
	followStopMaxPX float64
	// petMarginPX 桌宠与工作区边缘的安全间距。
	petMarginPX float64

	// ==== 物品生成与进食 ====
	// itemSpawnChance 每次移动时在屏幕随机合理位置生成食物 / 饮料的概率。
	itemSpawnChance float64
	// itemSpawnMinDistanceFactor 物品生成点与桌宠当前位置的最小距离（乘以桌宠边长），
	// 避免食物紧贴甚至压在桌宠脚下。
	itemSpawnMinDistanceFactor float64
	// itemEatDisplayMS 吃到物品后展示匹配状态图的时长。
	itemEatDisplayMS int64
	// itemSizeFactor 物品窗口边长相对桌宠边长的比例。
	itemSizeFactor float64
	// moodGainPerFood 拖拽投喂一次增加的心情值。
	moodGainPerFood int

	// ==== 点击互动 ====
	// clickBaseChance 单次点击透传消息的基础概率。
	clickBaseChance float64
	// clickMaxChance 连续点击递进后的概率上限。
	clickMaxChance float64
	// clickStreakWindowMS 两次点击间隔不超过该值时视为连续点击。
	clickStreakWindowMS int64
	// clickPerClickBonus 每多一次累计点击提升的概率。
	clickPerClickBonus float64
	// clickFastBonus 点击间隔越短带来的额外提升（间隔为 0 时取满值）。
	clickFastBonus float64
	// clickSendCooldownMS 成功透传后的最短发送间隔。
	clickSendCooldownMS int64

	// ==== 待机小动作（仅外观，不改变行为状态） ====
	// idleActivityIntervalMinMS / idleActivityIntervalMaxMS 两次待机小动作掷点之间的间隔。
	idleActivityIntervalMinMS int64
	idleActivityIntervalMaxMS int64
	// idleActivityDurationMinMS / idleActivityDurationMaxMS 单次待机小动作动画展示时长。
	idleActivityDurationMinMS int64
	idleActivityDurationMaxMS int64
	idleActivityChance        float64
	blinkMinMS                int64
	blinkMaxMS                int64
	blinkDurationMS           int64

	// ==== 时间提醒 ====
	// reminderCheckIntervalMS 提醒判定间隔。
	reminderCheckIntervalMS int64
	// reminderActiveIdleMS 用户最近输入距今不超过该值时视为仍在电脑前。
	reminderActiveIdleMS int64
	// reminderDisplayMS 桌面提醒气泡展示时长。
	reminderDisplayMS int64

	// seed 随机种子；0 表示使用默认固定种子。
	seed int64
}

// defaultPetConfig 返回默认参数。
func defaultPetConfig() petConfig {
	return petConfig{
		rollIntervalMS:          1000,
		lookAroundPerMinute:     0.8,
		lookAroundMinMS:         1800,
		lookAroundMaxMS:         3000,
		lookAroundStepMS:        900,
		lookAroundCooldownMinMS: 18000,
		lookAroundCooldownMaxMS: 32000,
		keyEchoPerMinute:        0.6,
		keyEchoCooldownMinMS:    300000,
		keyEchoCooldownMaxMS:    540000,
		keyEchoDailyCap:         0,
		keyEchoWindowMinMS:      5000,
		keyEchoWindowMaxMS:      9000,

		moveIntervalMinMS:     28000,
		moveIntervalMaxMS:     52000,
		randomPointChance:     0.58,
		moveMarginPX:          12,
		minMoveDistanceFactor: 1.2,
		walkSpeedPx:           160,
		followSpeedPx:         220,
		followMinMS:           2500,
		followMaxMS:           6000,
		petMarginPX:           8,

		itemSpawnChance:            0.30,
		itemSpawnMinDistanceFactor: 1.6,
		itemEatDisplayMS:           3000,
		itemSizeFactor:             0.44,
		moodGainPerFood:            5,

		clickBaseChance:     0.25,
		clickMaxChance:      0.9,
		clickStreakWindowMS: 1800,
		clickPerClickBonus:  0.12,
		clickFastBonus:      0.15,
		clickSendCooldownMS: 2500,

		idleActivityIntervalMinMS: 45000,
		idleActivityIntervalMaxMS: 90000,
		idleActivityDurationMinMS: 2200,
		idleActivityDurationMaxMS: 3800,
		idleActivityChance:        0.35,
		blinkMinMS:                3200,
		blinkMaxMS:                6500,
		blinkDurationMS:           120,

		reminderCheckIntervalMS: 15000,
		reminderActiveIdleMS:    180000,
		reminderDisplayMS:       8000,

		seed: 0x5A17C0DE,
	}
}

// normalize 修正非法参数，保证后续逻辑不会出现除零或倒挂区间。
func (c *petConfig) normalize() {
	if c.rollIntervalMS <= 0 {
		c.rollIntervalMS = 1000
	}
	clampRange(&c.lookAroundMinMS, &c.lookAroundMaxMS, 500)
	if c.lookAroundStepMS <= 0 {
		c.lookAroundStepMS = 900
	}
	if c.lookAroundPerMinute < 0 {
		c.lookAroundPerMinute = 0
	}
	clampRange(&c.lookAroundCooldownMinMS, &c.lookAroundCooldownMaxMS, 0)
	if c.keyEchoPerMinute < 0 {
		c.keyEchoPerMinute = 0
	}
	clampRange(&c.keyEchoCooldownMinMS, &c.keyEchoCooldownMaxMS, 0)
	clampRange(&c.keyEchoWindowMinMS, &c.keyEchoWindowMaxMS, 200)
	if c.keyEchoDailyCap < 0 {
		c.keyEchoDailyCap = 0
	}
	clampRange(&c.moveIntervalMinMS, &c.moveIntervalMaxMS, 200)
	c.randomPointChance = clampUnit(c.randomPointChance)
	if c.moveMarginPX < 0 {
		c.moveMarginPX = 0
	}
	if c.walkSpeedPx <= 0 {
		c.walkSpeedPx = 170
	}
	if c.followSpeedPx <= 0 {
		c.followSpeedPx = 240
	}
	clampRange(&c.followMinMS, &c.followMaxMS, 200)
	if c.followStopMaxPX > 0 && c.followStopMinPX > c.followStopMaxPX {
		c.followStopMinPX, c.followStopMaxPX = c.followStopMaxPX, c.followStopMinPX
	}
	if c.petMarginPX < 0 {
		c.petMarginPX = 0
	}
	c.itemSpawnChance = clampUnit(c.itemSpawnChance)
	if c.itemSpawnMinDistanceFactor < 0 {
		c.itemSpawnMinDistanceFactor = 0
	}
	if c.itemEatDisplayMS <= 0 {
		c.itemEatDisplayMS = 3600
	}
	if c.itemSizeFactor <= 0 {
		c.itemSizeFactor = 0.44
	}
	if c.moodGainPerFood <= 0 {
		c.moodGainPerFood = 5
	}
	c.clickBaseChance = clampUnit(c.clickBaseChance)
	c.clickMaxChance = clampUnit(c.clickMaxChance)
	if c.clickMaxChance < c.clickBaseChance {
		c.clickMaxChance = c.clickBaseChance
	}
	if c.clickStreakWindowMS <= 0 {
		c.clickStreakWindowMS = 1800
	}
	if c.clickPerClickBonus < 0 {
		c.clickPerClickBonus = 0
	}
	if c.clickFastBonus < 0 {
		c.clickFastBonus = 0
	}
	if c.clickSendCooldownMS < 0 {
		c.clickSendCooldownMS = 0
	}
	clampRange(&c.idleActivityIntervalMinMS, &c.idleActivityIntervalMaxMS, 1000)
	clampRange(&c.idleActivityDurationMinMS, &c.idleActivityDurationMaxMS, 200)
	c.idleActivityChance = clampUnit(c.idleActivityChance)
	clampRange(&c.blinkMinMS, &c.blinkMaxMS, 500)
	if c.blinkDurationMS <= 0 {
		c.blinkDurationMS = 120
	}
	if c.reminderCheckIntervalMS <= 0 {
		c.reminderCheckIntervalMS = 15000
	}
	if c.reminderActiveIdleMS <= 0 {
		c.reminderActiveIdleMS = 180000
	}
	if c.reminderDisplayMS <= 0 {
		c.reminderDisplayMS = 8000
	}
	if c.seed == 0 {
		c.seed = 0x5A17C0DE
	}
}

func clampRange(minValue, maxValue *int64, floor int64) {
	if *minValue < floor {
		*minValue = floor
	}
	if *maxValue < *minValue {
		*maxValue = *minValue
	}
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// uniformMS 在 [minValue, maxValue] 内均匀取毫秒值。
func uniformMS(rng petRNG, minValue, maxValue int64) int64 {
	if maxValue <= minValue {
		return minValue
	}
	return minValue + rng.Int63n(maxValue-minValue+1)
}
