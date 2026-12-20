package desktoppet

// brain.go 桌宠行为大脑：几何/事件/输入类型、状态机与互斥迁移。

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
	eventLookAroundStarted
	eventLookAroundFinished
	eventKeyEchoStarted
	eventKeyEchoFinished
	eventMoveStarted
	eventMoveFinished
	eventMouseFollowStarted
	eventMouseFollowFinished
	eventItemSpawned
	eventItemEaten
	eventItemDelivered
	eventDisplayFeedback
	eventStateDisplayStarted
	eventStateDisplayFinished
	eventDragStarted
	eventDragEnded
)

type petBrainEvent struct {
	Type       petBrainEventType
	AtMS       int64
	FromMode   petMode
	ToMode     petMode
	Mode       petMode
	View       int
	Frame      string
	FrameMS    int64
	Label      string
	Target     petPoint
	FromPoint  petPoint
	DurationMS int64
	Item       groundItem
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
	dayIndex              int32
}

// ==== 大脑 ====

type petBrain struct {
	cfg petConfig
	rng petRNG
	sm  petStateMachine
	pos petPoint

	// 固定停留 / 独立概率掷点
	lastRollMS   int64
	nextMoveAtMS int64
	viewIdx      int

	// 环视
	lookNextStepMS    int64
	nextLookAllowedMS int64
	// pendingLook 按键展示与环视同拍命中时，环视顺延到按键展示结束后的下一拍。
	pendingLook bool

	// 按键展示
	nextKeyAllowedMS int64
	keycapCountToday int
	dayIndex         int32
	hasDay           bool
	lastKeyMS        int64
	keycapSequence   uint64

	// 移动
	moveFrom       petPoint
	moveTo         petPoint
	moveStartMS    int64
	moveDurationMS int64
	moveDir        int
	followTarget   petPoint
	followStopMin  float64
	followStopMax  float64

	// 物品与自持展示反馈
	groundItem          *groundItem
	nextItemID          int64
	selfFeedbackUntilMS int64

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

// GroundItem 返回当前地面物品副本。
func (b *petBrain) GroundItem() (groundItem, bool) {
	if b.groundItem == nil {
		return groundItem{}, false
	}
	return *b.groundItem, true
}

// MoveGroundItem 更新地面物品位置（用户拖拽物品时调用）。
func (b *petBrain) MoveGroundItem(x, y float64) {
	if b.groundItem == nil {
		return
	}
	b.groundItem.X = x
	b.groundItem.Y = y
}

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
	case modeLookAround:
		b.lookNextStepMS = 0
		b.pendingLook = false
		b.nextLookAllowedMS = nowMS + uniformMS(b.rng, b.cfg.lookAroundCooldownMinMS, b.cfg.lookAroundCooldownMaxMS)
		b.emit(petBrainEvent{Type: eventLookAroundFinished, AtMS: nowMS, Mode: from})
	case modeKeyEcho:
		b.keycapSequence = 0
		b.lastKeyMS = -1
		b.nextKeyAllowedMS = nowMS + uniformMS(b.rng, b.cfg.keyEchoCooldownMinMS, b.cfg.keyEchoCooldownMaxMS)
		b.emit(petBrainEvent{Type: eventKeyEchoFinished, AtMS: nowMS, Mode: from})
	case modeFreeMove, modeItemSeek:
		b.moveDurationMS = 0
		b.moveStartMS = 0
		b.emit(petBrainEvent{Type: eventMoveFinished, AtMS: nowMS, Mode: from, Target: b.moveTo})
	case modeMouseFollow:
		b.emit(petBrainEvent{Type: eventMouseFollowFinished, AtMS: nowMS, Mode: from})
	case modeStateDisplay:
		b.selfFeedbackUntilMS = 0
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
		b.lastRollMS = nowMS
	case modeLookAround:
		b.lookNextStepMS = nowMS + b.cfg.lookAroundStepMS
		b.viewIdx = b.pickIdleViewExcluding(b.viewIdx)
		b.emit(petBrainEvent{Type: eventLookAroundStarted, AtMS: nowMS, Mode: to})
		b.emit(petBrainEvent{Type: eventIdleViewChanged, AtMS: nowMS, View: b.viewIdx})
	case modeKeyEcho:
		b.keycapCountToday++
		b.keycapSequence = 0
		b.lastKeyMS = -1
		b.emit(petBrainEvent{Type: eventKeyEchoStarted, AtMS: nowMS, Mode: to})
	case modeStateDisplay:
		b.emit(petBrainEvent{Type: eventStateDisplayStarted, AtMS: nowMS, Mode: to})
	case modeDragging:
		b.emit(petBrainEvent{Type: eventDragStarted, AtMS: nowMS, Mode: to})
	}
}

// pickIdleViewExcluding 按权重随机一个不同于当前朝向的待机视角。
func (b *petBrain) pickIdleViewExcluding(exclude int) int {
	total := 0.0
	for i, view := range idleViews {
		if i == exclude {
			continue
		}
		total += view.weight
	}
	if total <= 0 {
		return exclude
	}
	roll := b.rng.Float64() * total
	last := exclude
	for i, view := range idleViews {
		if i == exclude {
			continue
		}
		last = i
		roll -= view.weight
		if roll <= 0 {
			return i
		}
	}
	return last
}
