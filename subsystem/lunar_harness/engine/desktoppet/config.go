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
//   - 待机朝向按 cursorFacingIntervalMS 短间隔采样鼠标相对位置：上/下→正面，左/右→左前/右前；
//   - 待机朝向状态下用户按键按 15% 概率展示该键 2 秒，每 2 秒最多触发一次；
//   - 移动、按键展示由状态机统一进入 / 离开清理，同一时刻只有一个顶层行为状态。
type petConfig struct {
	// ==== 固定停留与待机朝向 ====
	// cursorFacingIntervalMS 待机时判断鼠标相对位置并更新朝向的短间隔（毫秒）。
	cursorFacingIntervalMS int64
	// ==== 按键展示（待机朝向状态下按键触发） ====
	// keyEchoChance 待机状态下单次按键命中展示的概率（0-1）。
	keyEchoChance float64
	// keyEchoDisplayMS 单次按键展示时长（毫秒）。
	keyEchoDisplayMS int64
	// keyEchoCooldownMS 两次按键展示触发之间的最小间隔（毫秒）。
	keyEchoCooldownMS int64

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

	// ==== 饥饿自主行为（小卖铺） ====
	// selfBuyChance 饱食度低于阈值时，每次自由移动判定选择“去小卖铺自行购买”的概率。
	selfBuyChance float64
	// shopSeekMinDurationMS 去小卖铺的最短移动时长（避免距离过近时瞬移）。
	shopSeekMinDurationMS int64

	// ==== 点击互动 ====
	// clickStreakWindowMS 两次点击间隔不超过该值时视为连续点击（只影响动作措辞）。
	clickStreakWindowMS int64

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
		cursorFacingIntervalMS: 120,
		keyEchoChance:          0.15,
		keyEchoDisplayMS:       2000,
		keyEchoCooldownMS:      2000,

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

		selfBuyChance:         0.55,
		shopSeekMinDurationMS: 300,

		clickStreakWindowMS: 1800,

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
	if c.cursorFacingIntervalMS < 30 {
		c.cursorFacingIntervalMS = 120
	}
	c.keyEchoChance = clampUnit(c.keyEchoChance)
	if c.keyEchoDisplayMS < 200 {
		c.keyEchoDisplayMS = 2000
	}
	if c.keyEchoCooldownMS < 0 {
		c.keyEchoCooldownMS = 0
	}
	if c.keyEchoCooldownMS < c.keyEchoDisplayMS {
		c.keyEchoCooldownMS = c.keyEchoDisplayMS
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
	c.selfBuyChance = clampUnit(c.selfBuyChance)
	if c.shopSeekMinDurationMS < 200 {
		c.shopSeekMinDurationMS = 300
	}
	if c.clickStreakWindowMS <= 0 {
		c.clickStreakWindowMS = 1800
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
