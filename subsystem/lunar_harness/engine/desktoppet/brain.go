package desktoppet

// brain.go 桌宠行为大脑：几何/事件/输入类型、状态机与互斥迁移。

import "math"

// ==== 几何类型 ====

type petWorkArea struct {
	left, top, right, bottom float64
}

type petRect struct {
	x, y, w, h float64
}

type petPoint struct {
	x, y float64
}

// ==== 事件类型 ====

type petBrainEventType int

const (
	eventModeChanged petBrainEventType = iota + 1
	eventIdleViewChanged
	eventKeyEchoStarted
	eventKeyEchoFinished
	eventMoveStarted
	eventMoveFinished
	eventMoveDirChanged
	eventMouseFollowStarted
	eventMouseFollowFinished
	eventShopArrived
	eventStateDisplayStarted
	eventStateDisplayFinished
	eventDragStarted
	eventDragEnded
)

// 小卖铺动作目的。
const (
	shopPurposeEatStock = "eat_stock" // 库存里已有食物：直接去吃
	shopPurposeSelfBuy  = "self_buy"  // 自行购买一份食物
)

type petBrainEvent struct {
	Type        petBrainEventType
	AtMS        int64
	FromMode    petMode
	ToMode      petMode
	Mode        petMode
	View        int
	Frame       string
	FrameMS     int64
	Label       string
	Target      petPoint
	FromPoint   petPoint
	DurationMS  int64
	Dir         int
	Pending     bool
	ShopPurpose string
}

// petKeycapEvent 键盘钩子投递的按键事件（由按键展示状态消费）。
type petKeycapEvent struct {
	vk        uint32
	modifiers uint32
	sequence  uint64
	atMS      int64
}

// ==== 输入 ====

type petBrainInput struct {
	nowMS                 int64
	workArea              petWorkArea
	pet                   petRect
	cursor                petPoint
	cursorValid           bool
	externalDisplayActive bool
	dragging              bool
	disabled              bool
	userInterrupt         bool

	// 饥饿自主行为输入（来自统一状态 petstate 与窗口层）。
	satiety      int
	hasInventory bool
	canBuyFood   bool
	// shop 小卖铺小摊旁的站位中心（屏幕坐标）；shopValid=false 表示小摊尚未就绪或不可达。
	shop      petPoint
	shopValid bool
	// walkReady 8 个方向行走动画是否已解码就绪；方向切换时未就绪则暂停移动等待。
	walkReady [8]bool
}

func (in *petBrainInput) walkDirReady(dir int) bool {
	if dir < 0 || dir >= len(in.walkReady) {
		return false
	}
	return in.walkReady[dir]
}

// ==== 大脑 ====

type petBrain struct {
	cfg petConfig
	rng petRNG
	sm  petStateMachine
	pos petPoint

	// 固定停留移动判定
	nextMoveAtMS int64
	// 待机朝向：按固定短间隔采样鼠标相对位置，决定正面 / 左前 / 右前。
	viewIdx           int
	nextFacingCheckMS int64

	// 按键展示：仅待机状态下由用户按键触发，带概率、时长与冷却。
	nextKeyAllowedMS int64
	lastKeyMS        int64
	keycapSequence   uint64

	// 移动
	moveFrom         petPoint
	moveTo           petPoint
	moveStartMS      int64
	moveDurationMS   int64
	moveDir          int
	moveDirEnteredMS int64
	movePaused       bool
	pauseStartMS     int64
	pendingDir       int
	shopPurpose      string
	followTarget     petPoint
	followStopMin    float64
	followStopMax    float64

	// 每拍临时量
	events     []petBrainEvent
	lastTickMS int64
	dtMS       int64
}

// newPetBrain 创建行为大脑。
func newPetBrain(cfg petConfig, rng petRNG) *petBrain {
	cfg.normalize()
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	b := &petBrain{
		cfg:        cfg,
		rng:        rng,
		lastTickMS: -1,
		lastKeyMS:  -1,
		moveDir:    0,
	}
	b.sm.mode = modeNone
	return b
}

// Mode 当前顶层状态。
func (b *petBrain) Mode() petMode { return b.sm.mode }

// ModeEnteredAtMS 当前状态进入时刻。
func (b *petBrain) ModeEnteredAtMS() int64 { return b.sm.enteredAtMS }

// ModeUntilMS 当前状态截止时刻（0 表示无截止）。
func (b *petBrain) ModeUntilMS() int64 { return b.sm.untilMS }

// Position 大脑记录的桌宠左上角位置。
func (b *petBrain) Position() petPoint { return b.pos }

// ViewIdx 当前待机朝向索引。
func (b *petBrain) ViewIdx() int { return b.viewIdx }

// WalkDir 当前行走方向索引（0-7）。
func (b *petBrain) WalkDir() int { return b.moveDir }

// WalkDirEnteredAtMS 当前行走方向切换时刻（用于行走帧动画计时，避免变向后从半截播放）。
func (b *petBrain) WalkDirEnteredAtMS() int64 {
	if b.moveDirEnteredMS > 0 {
		return b.moveDirEnteredMS
	}
	return b.sm.enteredAtMS
}

// MovePaused 当前是否因目标方向行走帧尚未加载而暂停移动。
func (b *petBrain) MovePaused() bool { return b.movePaused }

// PendingWalkDir 等待加载的方向索引（未暂停时等于当前方向）。
func (b *petBrain) PendingWalkDir() int {
	if b.movePaused {
		return b.pendingDir
	}
	return b.moveDir
}

// ShopPurpose 当前 / 最近一次小卖铺觅食的目的。
func (b *petBrain) ShopPurpose() string { return b.shopPurpose }

// TakeEvents 取出并清空事件队列。
func (b *petBrain) TakeEvents() []petBrainEvent {
	out := b.events
	b.events = nil
	return out
}

func (b *petBrain) emit(ev petBrainEvent) {
	b.events = append(b.events, ev)
}

// ==== 状态迁移 ====

// enter 离开旧状态并进入新状态；返回是否迁移成功。
func (b *petBrain) enter(to petMode, nowMS, untilMS int64) bool {
	if !b.sm.canEnter(to) {
		return false
	}
	from := b.sm.mode
	b.leaveMode(from, nowMS)
	b.sm.enter(to, nowMS, untilMS)
	b.emit(petBrainEvent{Type: eventModeChanged, AtMS: nowMS, FromMode: from, ToMode: to, Mode: to})
	b.onEnterMode(to, nowMS)
	return true
}

// leaveMode 离开状态时清理全部残留数据并发出收尾事件。
func (b *petBrain) leaveMode(from petMode, nowMS int64) {
	switch from {
	case modeKeyEcho:
		b.keycapSequence = 0
		b.lastKeyMS = -1
		b.emit(petBrainEvent{Type: eventKeyEchoFinished, AtMS: nowMS, Mode: from})
	case modeFreeMove, modeShopSeek:
		b.moveDurationMS = 0
		b.moveStartMS = 0
		b.movePaused = false
		if from == modeShopSeek {
			b.shopPurpose = ""
		}
		b.emit(petBrainEvent{Type: eventMoveFinished, AtMS: nowMS, Mode: from, Target: b.moveTo})
	case modeMouseFollow:
		b.movePaused = false
		b.emit(petBrainEvent{Type: eventMouseFollowFinished, AtMS: nowMS, Mode: from})
	case modeStateDisplay:
		b.emit(petBrainEvent{Type: eventStateDisplayFinished, AtMS: nowMS, Mode: from})
	case modeDragging:
		b.emit(petBrainEvent{Type: eventDragEnded, AtMS: nowMS, Mode: from})
	}
}

// onEnterMode 进入状态时的初始化与开始事件。
func (b *petBrain) onEnterMode(to petMode, nowMS int64) {
	switch to {
	case modeIdle:
		b.nextMoveAtMS = nowMS + uniformMS(b.rng, b.cfg.moveIntervalMinMS, b.cfg.moveIntervalMaxMS)
		// 进入待机后立刻按当前鼠标位置校正朝向，不等下一个采样周期。
		b.nextFacingCheckMS = 0
	case modeKeyEcho:
		b.keycapSequence = 0
		b.lastKeyMS = -1
		b.emit(petBrainEvent{Type: eventKeyEchoStarted, AtMS: nowMS, Mode: to})
	case modeStateDisplay:
		b.emit(petBrainEvent{Type: eventStateDisplayStarted, AtMS: nowMS, Mode: to})
	case modeDragging:
		b.emit(petBrainEvent{Type: eventDragStarted, AtMS: nowMS, Mode: to})
	}
}

// cursorFacingView 将鼠标相对桌宠中心的位置划分为四个方位区：
// 左 / 右区对应左前 / 右前，上 / 下区（含对角线平局与中心）对应正面。
func cursorFacingView(cursor petPoint, pet petRect) int {
	cx := pet.x + pet.w*0.5
	cy := pet.y + pet.h*0.5
	dx := cursor.x - cx
	dy := cursor.y - cy
	adx := math.Abs(dx)
	ady := math.Abs(dy)
	if adx > ady {
		if dx < 0 {
			return idleViewLeft
		}
		return idleViewRight
	}
	return idleViewFront
}
