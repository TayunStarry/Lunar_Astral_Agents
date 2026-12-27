package life

// type.go 生活体系的类型定义。
//
// 生活系统负责三件事：固定维护（每日心情浮动 / 心情 / 对他人态度）、
// 在长时间空闲时唤醒一个人格，以及推进生活事件步骤与完成事件的日记任务。
// 记忆整理不在这里：窗口轮转时由人格链的轮转管线异步完成。
// 生活侧不生成聊天正文、不派发执行器，所有说话与工具调用都发生在人格回合里。

// State 生活体系持久化状态。
type State struct {
	Version int `json:"version"`
	// LastWakeAt 上次唤醒人格的时间（Unix 秒）
	LastWakeAt int64 `json:"last_wake_at,omitempty"`
	// LastWakePersona 上次被唤醒的人格：下次唤醒另一个人，保证双方都有发起机会
	LastWakePersona string `json:"last_wake_persona,omitempty"`
	// Event 生活事件系统的持久化状态：日切、当前事件、进度与日记任务。
	Event     EventState `json:"event,omitempty"`
	UpdatedAt int64      `json:"updated_at"`
}
