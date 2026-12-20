package desktoppet

// state.go 桌宠行为状态枚举与合法迁移表。
//
// 用户按键响应、自由移动、随机朝向、状态展示、鼠标追踪、物品追踪与拖拽都是
// 互斥的顶层状态：任一时刻只有一个活动状态，进入新状态前必须先离开旧状态，
// 由 petBrain 统一执行离开清理，避免异常状态残留。

// petMode 桌宠行为状态。
type petMode int

const (
	// modeNone 尚未初始化。
	modeNone petMode = iota
	// modeIdle 固定停留（可眨眼 / 小动作，等待下一次概率判定）。
	modeIdle
	// modeLookAround 随机朝向（环视周围）。
	modeLookAround
	// modeKeyEcho 用户按键内容展示。
	modeKeyEcho
	// modeStateDisplay 状态展示（智能体状态 / 提醒 / 进食反馈 / 截图与语音等待）。
	modeStateDisplay
	// modeFreeMove 自由移动（移动到随机可视坐标点）。
	modeFreeMove
	// modeMouseFollow 鼠标追踪。
	modeMouseFollow
	// modeItemSeek 自动追踪地面上的食物 / 饮料。
	modeItemSeek
	// modeDragging 被用户拖拽。
	modeDragging
)

// String 返回状态标识（测试与日志使用）。
func (m petMode) String() string {
	switch m {
	case modeNone:
		return "none"
	case modeIdle:
		return "idle"
	case modeLookAround:
		return "look_around"
	case modeKeyEcho:
		return "key_echo"
	case modeStateDisplay:
		return "state_display"
	case modeFreeMove:
		return "free_move"
	case modeMouseFollow:
		return "mouse_follow"
	case modeItemSeek:
		return "item_seek"
	case modeDragging:
		return "dragging"
	default:
		return "unknown"
	}
}

// Label 返回面向用户的中文状态描述（点击透传消息内容使用）。
func (m petMode) Label() string {
	switch m {
	case modeLookAround:
		return "东张西望"
	case modeKeyEcho:
		return "看按键"
	case modeStateDisplay:
		return "状态展示"
	case modeFreeMove:
		return "散步"
	case modeMouseFollow:
		return "追着鼠标跑"
	case modeItemSeek:
		return "找好吃的"
	case modeDragging:
		return "被抱起来了"
	default:
		return "待机"
	}
}

// isMovingMode 是否为移动类状态（由大脑逐拍推进位置）。
func (m petMode) isMovingMode() bool {
	return m == modeFreeMove || m == modeMouseFollow || m == modeItemSeek
}

// allowedTransitions 合法迁移表。
//
// 规则：
//   - 任意状态都可以被拖拽打断（进入 dragging）；
//   - 任意非拖拽状态都可以进入状态展示（展示独占并取消其余行为）；
//   - idle 可以进入任一行为；
//   - 行为之间不直接互切：look/key/move/follow 只能先回到 idle 或进入独占状态。
func allowedTransitions(from, to petMode) bool {
	if from == to {
		return false
	}
	if from == modeNone {
		return to != modeNone
	}
	if to == modeDragging || to == modeStateDisplay {
		return true
	}
	if from == modeDragging || from == modeStateDisplay {
		return to == modeIdle
	}
	if from == modeIdle {
		return to == modeLookAround || to == modeKeyEcho || to == modeFreeMove || to == modeMouseFollow || to == modeItemSeek
	}
	// look / key / freeMove / follow / itemSeek 只能回到 idle 或被独占状态打断。
	switch to {
	case modeIdle:
		return true
	case modeFreeMove, modeMouseFollow, modeItemSeek:
		// 物品追踪在移动触发时由 idle 进入；移动中不直接互相切换。
		return false
	default:
		return false
	}
}

// petStateMachine 记录当前状态与进入时刻，所有迁移经由 canEnter 校验。
type petStateMachine struct {
	mode        petMode
	enteredAtMS int64
	untilMS     int64
}

// canEnter 判断从当前状态迁移到目标状态是否合法。
func (s *petStateMachine) canEnter(to petMode) bool {
	return allowedTransitions(s.mode, to)
}

// enter 执行状态切换并返回旧状态。
func (s *petStateMachine) enter(to petMode, nowMS, untilMS int64) petMode {
	from := s.mode
	s.mode = to
	s.enteredAtMS = nowMS
	s.untilMS = untilMS
	return from
}
