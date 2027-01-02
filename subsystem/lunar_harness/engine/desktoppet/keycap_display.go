package desktoppet

// keycap_display.go 本体按键展示模型：单次按键的当前展示状态。

// ==== 本体按键展示模型 ====
//
// 按键展示由待机状态下的一次按键触发决定：命中后一次只展示一个按键，
// 持续 keyEchoDisplayMS 后由行为大脑自动回到待机；展示期间不接收新按键，
// 也不创建额外的键帽叠加窗口。

const (
	// 按键节流（毫秒）：过滤同一拍内的重复 keydown。
	keycapKeyThrottleMS = 80
)

// keycapFrame 已预乘 alpha 的 BGRA 键帽帧。
type keycapFrame struct {
	width  int
	height int
	pixels []byte
}

// keycapEntry 一次按键展示条目。
type keycapEntry struct {
	vk        uint32
	modifiers uint32
	atMS      int64
}

// keycapDisplay 本体当前展示的单个按键；新按键仅在状态离开后重新触发。
type keycapDisplay struct {
	current    keycapEntry
	hasCurrent bool
}

// newKeycapDisplay 创建空的按键展示状态。
func newKeycapDisplay() *keycapDisplay {
	return &keycapDisplay{}
}

// Show 记录本次要展示的单个按键。
func (d *keycapDisplay) Show(entry keycapEntry) {
	d.current = entry
	d.hasCurrent = true
}

// Current 返回当前展示的按键；没有展示内容时返回 false。
func (d *keycapDisplay) Current() (keycapEntry, bool) {
	return d.current, d.hasCurrent
}

// Visible 当前是否有按键在展示。
func (d *keycapDisplay) Visible() bool {
	return d.hasCurrent
}

// Clear 清空当前按键。
func (d *keycapDisplay) Clear() {
	d.current = keycapEntry{}
	d.hasCurrent = false
}
