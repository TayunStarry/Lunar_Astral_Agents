package desktoppet

// mood.go 月华心情值模型。
//
// 物品被拖拽投喂到桌宠身上时立即增加心情值；自动追踪吃掉物品不增加。
// 本地数值只负责桌面反馈，同时通过注入的钩子同步到愿望链心情系统。

import "sync"

// moodState 线程安全的心情值容器（0-100）。
type moodState struct {
	mu    sync.Mutex
	value int
}

// newMoodState 创建初始心情值。
func newMoodState(initial int) *moodState {
	return &moodState{value: clampMood(initial)}
}

// Value 读取当前心情值。
func (m *moodState) Value() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.value
}

// Add 增加心情值并返回新值。
func (m *moodState) Add(delta int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.value = clampMood(m.value + delta)
	return m.value
}

func clampMood(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// moodNudgeHook 同步心情到月华人格（由装配层注入，nil 时仅维护本地数值）。
var (
	moodHookMu      sync.RWMutex
	moodNudgeHookFn func(label string, strength float64)
)

// SetMoodNudgeHook 注入心情联动钩子（测试可替换）。
func SetMoodNudgeHook(hook func(label string, strength float64)) {
	moodHookMu.Lock()
	moodNudgeHookFn = hook
	moodHookMu.Unlock()
}

func nudgeLunarMood(label string, strength float64) {
	moodHookMu.RLock()
	hook := moodNudgeHookFn
	moodHookMu.RUnlock()
	if hook != nil {
		hook(label, strength)
	}
}
