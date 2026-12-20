package desktoppet

// keycap_display.go 本体按键展示模型：待显示队列、切换节拍与淡出状态。

// ==== 本体按键展示模型 ====
//
// 桌宠本体一次只展示一个按键：按键先进入待显示队列，当前按键至少停留
// keycapSwitchMS 才切换到队列中的下一个，避免用户连续打字时画面跟着闪烁。
// 不再创建额外的键帽叠加窗口（那会像突兀的分身）。

const (
	// keycapSwitchMS 单个按键在本体上的停留 / 切换间隔（毫秒）。
	keycapSwitchMS = 2000
	// keycapPendingCap 待显示队列上限，超出时丢弃最旧的条目。
	keycapPendingCap = 8
	// 按键节流（毫秒）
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

// keycapDisplay 本体按键展示状态：当前按键 + 待切换队列。
type keycapDisplay struct {
	current    keycapEntry
	hasCurrent bool
	shownAtMS  int64
	pending    []keycapEntry
}

// newKeycapDisplay 创建空的按键展示状态。
func newKeycapDisplay() *keycapDisplay {
	return &keycapDisplay{}
}

// Push 提交一次按键。
//
// 当前没有按键在展示时立即生效并返回 true；否则进入待显示队列，
// 等当前按键停留满 keycapSwitchMS 后由 Tick / Push 切换。
func (d *keycapDisplay) Push(vk, modifiers uint32, nowMS int64) bool {
	entry := keycapEntry{vk: vk, modifiers: modifiers, atMS: nowMS}
	if !d.hasCurrent {
		d.current = entry
		d.hasCurrent = true
		d.shownAtMS = nowMS
		return true
	}
	d.enqueue(entry)
	if nowMS-d.shownAtMS >= keycapSwitchMS {
		d.advance(nowMS)
		return true
	}
	return false
}

func (d *keycapDisplay) enqueue(entry keycapEntry) {
	d.pending = append(d.pending, entry)
	for len(d.pending) > keycapPendingCap {
		d.pending = d.pending[1:]
	}
}

func (d *keycapDisplay) advance(nowMS int64) {
	if len(d.pending) == 0 {
		return
	}
	d.current = d.pending[0]
	d.pending = d.pending[1:]
	d.hasCurrent = true
	d.shownAtMS = nowMS
}

// Tick 推进展示：当前按键停留满 keycapSwitchMS 时切换到下一个待显示按键。
// 返回当前按键、是否发生切换、是否仍有按键需要展示。
func (d *keycapDisplay) Tick(nowMS int64) (keycapEntry, bool, bool) {
	if !d.hasCurrent {
		if len(d.pending) > 0 {
			d.advance(nowMS)
			return d.current, true, true
		}
		return keycapEntry{}, false, false
	}
	if nowMS-d.shownAtMS >= keycapSwitchMS && len(d.pending) > 0 {
		d.advance(nowMS)
		return d.current, true, true
	}
	return d.current, false, true
}

// Visible 当前是否有按键在展示。
func (d *keycapDisplay) Visible() bool {
	return d.hasCurrent
}

// PendingCount 待切换的按键数量（测试与诊断使用）。
func (d *keycapDisplay) PendingCount() int {
	return len(d.pending)
}

// Clear 清空当前按键与待显示队列。
func (d *keycapDisplay) Clear() {
	d.current = keycapEntry{}
	d.hasCurrent = false
	d.shownAtMS = 0
	d.pending = nil
}
