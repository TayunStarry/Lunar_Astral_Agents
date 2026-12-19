package desktoppet

// behavior.go 桌宠随机行为状态机：按键回显（BEH-07）与追逐鼠标（BEH-06）。
//
// 纯逻辑，不创建窗口、不安装钩子：两种行为都由定时独立掷点随机触发，
// 带冷却、每日上限与互斥；追逐在「追到光标」或「追踪时长超时」时结束。

import (
	"math"
	"math/rand"
)

type petBehaviorKind int

const (
	behaviorIdle petBehaviorKind = iota
	behaviorMouseFollow
	behaviorKeycapEcho
)

type petBehaviorEventType int

const (
	eventMouseFollowStarted petBehaviorEventType = iota + 1
	eventMouseFollowFinished
	eventKeycapWindowOpened
	eventKeycapWindowClosed
)

type petWorkArea struct {
	left, top, right, bottom float64
}

type petRect struct {
	x, y, w, h float64
}

type petPoint struct {
	x, y float64
}

// petBehaviorConfig 随机行为参数（沿用既定默认值）。
type petBehaviorConfig struct {
	// 每分钟独立触发概率；每次 roll 使用 p * rollIntervalMS / 60000。
	mouseFollowPerMinute float64
	keycapEchoPerMinute  float64
	rollIntervalMS       int64

	mouseFollowCooldownMinMS int64
	mouseFollowCooldownMaxMS int64
	keycapCooldownMinMS      int64
	keycapCooldownMaxMS      int64
	keycapDailyCap           int

	keycapWindowMinMS int64
	keycapWindowMaxMS int64
	mouseFollowMinMS  int64
	mouseFollowMaxMS  int64

	// 追逐停止带（宠物中心到光标中心距离）：为 0 时按桌宠尺寸比例自适应。
	followStopMinPX float64
	followStopMaxPX float64
	followSpeedPx   float64
	petMarginPX     float64

	seed int64
}

// defaultPetBehaviorConfig 默认配置：追逐约 8%/分钟，按键回显约 6%/分钟。
func defaultPetBehaviorConfig() petBehaviorConfig {
	return petBehaviorConfig{
		mouseFollowPerMinute:     0.08,
		keycapEchoPerMinute:      0.06,
		rollIntervalMS:           1000,
		mouseFollowCooldownMinMS: 180000,
		mouseFollowCooldownMaxMS: 360000,
		keycapCooldownMinMS:      300000,
		keycapCooldownMaxMS:      600000,
		keycapDailyCap:           12,
		keycapWindowMinMS:        8000,
		keycapWindowMaxMS:        15000,
		mouseFollowMinMS:         3000,
		mouseFollowMaxMS:         8000,
		followStopMinPX:          0,
		followStopMaxPX:          0,
		followSpeedPx:            240,
		petMarginPX:              8,
		seed:                     0x5A17C0DE,
	}
}

// petBehaviorInput 每次 tick 输入。
type petBehaviorInput struct {
	nowMS         int64
	workArea      petWorkArea
	pet           petRect
	cursor        petPoint
	cursorValid   bool
	stillPhase    bool
	fullscreen    bool
	disabled      bool
	userInterrupt bool
	dayIndex      int32
}

// petBehaviorStatus 当前行为状态输出。
type petBehaviorStatus struct {
	active              petBehaviorKind
	activeUntilMS       int64
	followTarget        petPoint
	followDesired       petPoint
	followReached       bool
	followDistancePX    float64
	keycapActive        bool
	keycapEventsEmitted int
}

type petBehaviorEvent struct {
	eventType petBehaviorEventType
	kind      petBehaviorKind
	atMS      int64
}

type petKeycapEvent struct {
	vk        uint32
	modifiers uint32
	sequence  uint64
	atMS      int64
}

type petBehaviorController struct {
	cfg                 petBehaviorConfig
	rng                 *rand.Rand
	status              petBehaviorStatus
	events              []petBehaviorEvent
	lastTickMS          int64
	lastRollMS          int64
	nextMouseAllowedMS  int64
	nextKeycapAllowedMS int64
	lastKeyMS           int64
	keycapSequence      uint64
	keycapCountToday    int
	currentDay          int32
	hasDay              bool
}

// newPetBehaviorController 创建并规范化行为控制器。
func newPetBehaviorController(cfg petBehaviorConfig) *petBehaviorController {
	if cfg.rollIntervalMS <= 0 {
		cfg.rollIntervalMS = 1000
	}
	if cfg.keycapDailyCap < 0 {
		cfg.keycapDailyCap = 0
	}
	if cfg.keycapWindowMinMS > cfg.keycapWindowMaxMS {
		cfg.keycapWindowMinMS, cfg.keycapWindowMaxMS = cfg.keycapWindowMaxMS, cfg.keycapWindowMinMS
	}
	if cfg.mouseFollowMinMS > cfg.mouseFollowMaxMS {
		cfg.mouseFollowMinMS, cfg.mouseFollowMaxMS = cfg.mouseFollowMaxMS, cfg.mouseFollowMinMS
	}
	if cfg.mouseFollowCooldownMinMS > cfg.mouseFollowCooldownMaxMS {
		cfg.mouseFollowCooldownMinMS, cfg.mouseFollowCooldownMaxMS = cfg.mouseFollowCooldownMaxMS, cfg.mouseFollowCooldownMinMS
	}
	if cfg.keycapCooldownMinMS > cfg.keycapCooldownMaxMS {
		cfg.keycapCooldownMinMS, cfg.keycapCooldownMaxMS = cfg.keycapCooldownMaxMS, cfg.keycapCooldownMinMS
	}
	if cfg.followStopMaxPX > 0 && cfg.followStopMinPX > cfg.followStopMaxPX {
		cfg.followStopMinPX, cfg.followStopMaxPX = cfg.followStopMaxPX, cfg.followStopMinPX
	}
	if cfg.followStopMinPX < 0 {
		cfg.followStopMinPX = 0
	}
	if cfg.followSpeedPx <= 0 {
		cfg.followSpeedPx = 240
	}
	if cfg.petMarginPX < 0 {
		cfg.petMarginPX = 0
	}
	controller := &petBehaviorController{
		cfg:        cfg,
		rng:        rand.New(rand.NewSource(cfg.seed)),
		lastTickMS: -1,
		lastRollMS: -1,
		lastKeyMS:  -1,
	}
	controller.Reset(0)
	controller.lastTickMS = -1
	controller.lastRollMS = -1
	return controller
}

// Reset 重置时间基准、活动状态与每日计数。
func (c *petBehaviorController) Reset(nowMS int64) {
	c.status = petBehaviorStatus{}
	c.events = nil
	c.lastTickMS = nowMS
	c.lastRollMS = nowMS
	c.nextMouseAllowedMS = 0
	c.nextKeycapAllowedMS = 0
	c.lastKeyMS = -1
	c.keycapSequence = 0
	c.keycapCountToday = 0
	c.currentDay = 0
	c.hasDay = false
}

// clampPetTopLeft 把桌宠左上角约束在工作区内。
func clampPetTopLeft(pet petRect, area petWorkArea, margin float64, desired petPoint) petPoint {
	minX := area.left + margin
	maxX := area.right - margin - pet.w
	minY := area.top + margin
	maxY := area.bottom - margin - pet.h
	if maxX >= minX {
		if desired.x < minX {
			desired.x = minX
		}
		if desired.x > maxX {
			desired.x = maxX
		}
	} else {
		desired.x = minX
	}
	if maxY >= minY {
		if desired.y < minY {
			desired.y = minY
		}
		if desired.y > maxY {
			desired.y = maxY
		}
	} else {
		desired.y = minY
	}
	return desired
}

// followStopBand 当前桌宠尺寸对应的停止带（中心到光标距离）。
func (c *petBehaviorController) followStopBand(pet petRect) (float64, float64) {
	if c.cfg.followStopMaxPX > 0 {
		return c.cfg.followStopMinPX, c.cfg.followStopMaxPX
	}
	minStop := math.Max(40, pet.w*0.31)
	maxStop := math.Max(minStop+12, pet.w*0.55)
	return minStop, maxStop
}

func (c *petBehaviorController) rollHits(perMinute float64) bool {
	if perMinute <= 0 {
		return false
	}
	p := perMinute * float64(c.cfg.rollIntervalMS) / 60000.0
	if p >= 1 {
		return true
	}
	return c.rng.Float64() < p
}

func (c *petBehaviorController) uniformMS(minValue, maxValue int64) int64 {
	if maxValue <= minValue {
		return minValue
	}
	return minValue + c.rng.Int63n(maxValue-minValue+1)
}

func (c *petBehaviorController) startMouseFollow(input *petBehaviorInput, nowMS int64) {
	c.status.active = behaviorMouseFollow
	c.status.activeUntilMS = nowMS + c.uniformMS(c.cfg.mouseFollowMinMS, c.cfg.mouseFollowMaxMS)
	c.status.followReached = false
	c.computeFollowTarget(input)
	c.status.followDesired = petPoint{x: input.pet.x, y: input.pet.y}
	cx := input.pet.x + input.pet.w/2
	cy := input.pet.y + input.pet.h/2
	c.status.followDistancePX = math.Hypot(cx-input.cursor.x, cy-input.cursor.y)
	c.events = append(c.events, petBehaviorEvent{
		eventType: eventMouseFollowStarted,
		kind:      behaviorMouseFollow,
		atMS:      nowMS,
	})
}

func (c *petBehaviorController) startKeycapEcho(nowMS int64) {
	c.status.active = behaviorKeycapEcho
	c.status.activeUntilMS = nowMS + c.uniformMS(c.cfg.keycapWindowMinMS, c.cfg.keycapWindowMaxMS)
	c.status.keycapActive = true
	c.status.keycapEventsEmitted = 0
	c.status.followTarget = petPoint{}
	c.status.followDesired = petPoint{}
	c.status.followReached = false
	c.status.followDistancePX = 0
	c.lastKeyMS = -1
	c.keycapSequence = 0
	c.keycapCountToday++
	c.events = append(c.events, petBehaviorEvent{
		eventType: eventKeycapWindowOpened,
		kind:      behaviorKeycapEcho,
		atMS:      nowMS,
	})
}

func (c *petBehaviorController) finishActive(nowMS int64) {
	switch c.status.active {
case behaviorMouseFollow:
		c.nextMouseAllowedMS = nowMS + c.uniformMS(c.cfg.mouseFollowCooldownMinMS, c.cfg.mouseFollowCooldownMaxMS)
		c.events = append(c.events, petBehaviorEvent{
			eventType: eventMouseFollowFinished,
			kind:      behaviorMouseFollow,
			atMS:      nowMS,
		})
	case behaviorKeycapEcho:
		c.nextKeycapAllowedMS = nowMS + c.uniformMS(c.cfg.keycapCooldownMinMS, c.cfg.keycapCooldownMaxMS)
		c.events = append(c.events, petBehaviorEvent{
			eventType: eventKeycapWindowClosed,
			kind:      behaviorKeycapEcho,
			atMS:      nowMS,
		})
	}
	c.status.active = behaviorIdle
	c.status.activeUntilMS = 0
	c.status.keycapActive = false
	c.status.followReached = false
	c.status.followTarget = petPoint{}
	c.status.followDesired = petPoint{}
	c.status.followDistancePX = 0
	c.lastKeyMS = -1
}

// computeFollowTarget 计算追逐目标左上角：宠物中心停在光标外停止带处（工作区内裁剪）。
func (c *petBehaviorController) computeFollowTarget(input *petBehaviorInput) {
	cx := input.pet.x + input.pet.w/2
	cy := input.pet.y + input.pet.h/2
	dx := cx - input.cursor.x
	dy := cy - input.cursor.y
	distance := math.Hypot(dx, dy)
	if distance < 1e-6 {
		dx = -0.7071067811865476
		dy = -0.7071067811865476
		distance = 1.0
	}
	minStop, maxStop := c.followStopBand(input.pet)
	stopRadius := distance
	if stopRadius < minStop {
		stopRadius = minStop
	}
	if stopRadius > maxStop {
		stopRadius = maxStop
	}
	ux := dx / distance
	uy := dy / distance
	desired := petPoint{
		x: input.cursor.x + ux*stopRadius - input.pet.w/2,
		y: input.cursor.y + uy*stopRadius - input.pet.h/2,
	}
	c.status.followTarget = clampPetTopLeft(input.pet, input.workArea, c.cfg.petMarginPX, desired)
}

// updateFollow 按速度上限向目标移动一帧；到位时置 followReached。
func (c *petBehaviorController) updateFollow(input *petBehaviorInput, dtMS int64) {
	current := petPoint{x: input.pet.x, y: input.pet.y}
	dx := c.status.followTarget.x - current.x
	dy := c.status.followTarget.y - current.y
	distance := math.Hypot(dx, dy)
	if dtMS < 0 {
		dtMS = 0
	}
	maxStep := c.cfg.followSpeedPx * float64(dtMS) / 1000.0
	desired := current
	if distance > 0 && maxStep > 0 {
		if distance <= 2.0 || maxStep >= distance {
			desired = c.status.followTarget
			c.status.followReached = true
		} else {
			ratio := maxStep / distance
			desired = petPoint{x: current.x + dx*ratio, y: current.y + dy*ratio}
			c.status.followReached = false
		}
	} else if distance <= 2.0 {
		desired = c.status.followTarget
		c.status.followReached = true
	} else {
		c.status.followReached = false
	}
	c.status.followDesired = clampPetTopLeft(input.pet, input.workArea, c.cfg.petMarginPX, desired)
	cx := c.status.followDesired.x + input.pet.w/2
	cy := c.status.followDesired.y + input.pet.h/2
	c.status.followDistancePX = math.Hypot(cx-input.cursor.x, cy-input.cursor.y)
}

// Tick 推进一次随机行为状态机。
func (c *petBehaviorController) Tick(input petBehaviorInput) {
	if c.lastTickMS < 0 {
		c.lastTickMS = input.nowMS
		c.lastRollMS = input.nowMS
	}
	if !c.hasDay {
		c.currentDay = input.dayIndex
		c.hasDay = true
	} else if input.dayIndex != c.currentDay {
		c.currentDay = input.dayIndex
		c.keycapCountToday = 0
	}
	dtMS := input.nowMS - c.lastTickMS
	if dtMS < 0 {
		dtMS = 0
	}
	c.lastTickMS = input.nowMS

	// 全局禁用、独占全屏或明确打断时立即收尾。
	if c.status.active != behaviorIdle && (input.disabled || input.fullscreen || input.userInterrupt) {
		c.finishActive(input.nowMS)
	}

	switch c.status.active {
case behaviorMouseFollow:
		if input.stillPhase || !input.cursorValid || input.nowMS >= c.status.activeUntilMS {
			c.finishActive(input.nowMS)
		} else {
			// 每一拍重新瞄准当前光标位置，实现真正追逐光标。
			c.computeFollowTarget(&input)
			c.updateFollow(&input, dtMS)
			if c.status.followReached || input.nowMS >= c.status.activeUntilMS {
				// 追到光标或追踪时长超时 → 结束追逐。
				c.finishActive(input.nowMS)
			}
		}
	case behaviorKeycapEcho:
		if input.nowMS >= c.status.activeUntilMS {
			c.finishActive(input.nowMS)
		}
	}

	if c.status.active != behaviorIdle {
		return
	}
	if input.disabled || input.fullscreen || input.userInterrupt {
		return
	}

	for c.lastRollMS+c.cfg.rollIntervalMS <= input.nowMS {
		c.lastRollMS += c.cfg.rollIntervalMS
		mouseEligible := !input.stillPhase && input.cursorValid && input.nowMS >= c.nextMouseAllowedMS
		if mouseEligible && c.rollHits(c.cfg.mouseFollowPerMinute) {
			c.startMouseFollow(&input, input.nowMS)
			break
		}
		keycapEligible := input.nowMS >= c.nextKeycapAllowedMS && c.keycapCountToday < c.cfg.keycapDailyCap
		if keycapEligible && c.rollHits(c.cfg.keycapEchoPerMinute) {
			c.startKeycapEcho(input.nowMS)
			break
		}
	}
}

// OnKeyDown 仅在按键回显窗口内接受 keydown（80ms 节流，不缓存/记录文本）。
func (c *petBehaviorController) OnKeyDown(nowMS int64, vk, modifiers uint32) (petKeycapEvent, bool) {
	if c.status.active != behaviorKeycapEcho {
		return petKeycapEvent{}, false
	}
	if nowMS >= c.status.activeUntilMS {
		return petKeycapEvent{}, false
	}
	if c.lastKeyMS >= 0 && nowMS-c.lastKeyMS < keycapKeyThrottleMS {
		return petKeycapEvent{}, false
	}
	c.lastKeyMS = nowMS
	c.keycapSequence++
	c.status.keycapEventsEmitted++
	return petKeycapEvent{
		vk:        vk,
		modifiers: modifiers,
		sequence:  c.keycapSequence,
		atMS:      nowMS,
	}, true
}

// TakeEvents 取出并清空待处理事件。
func (c *petBehaviorController) TakeEvents() []petBehaviorEvent {
	out := c.events
	c.events = nil
	return out
}
