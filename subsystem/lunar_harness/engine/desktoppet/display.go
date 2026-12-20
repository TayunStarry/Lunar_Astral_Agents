package desktoppet

// display.go 桌宠「状态展示」内容分层。
//
// 状态展示是独占的顶层行为状态，本文件只负责决定展示哪张状态图与哪段文字：
//   - 语音等待 / 截图反馈等本地瞬时状态优先级最高；
//   - 提醒气泡与进食反馈次之；
//   - 智能体运行状态最低，带心跳超时。
// 分层过期后自动移除，保证展示结束不会残留覆盖帧或状态文字。

// 展示层种类标识。
const (
	displayLayerAgent      = "agent"
	displayLayerReminder   = "reminder"
	displayLayerFeedback   = "feedback"
	displayLayerScreenshot = "screenshot"
	displayLayerVoice      = "voice"
	displayLayerVoiceLabel = "voice_label"
)

// 展示层优先级（数值越大越优先）。
const (
	displayPriorityAgent      = 10
	displayPriorityReminder   = 30
	displayPriorityFeedback   = 40
	displayPriorityScreenshot = 55
	displayPriorityVoice      = 60
	displayPriorityVoiceLabel = 70
)

// displayLayer 一条展示请求。
type displayLayer struct {
	// Kind 层种类，用于覆盖或清除。
	Kind string
	// Priority 优先级。
	Priority int
	// Frame 状态图（空串表示只提供文字）。
	Frame string
	// Label 状态文字（空串表示不显示文字）。
	Label string
	// UntilMS 过期时刻；0 表示不过期（需显式清除）。
	UntilMS int64
	// Order 写入顺序，同优先级时后写入者优先。
	Order int64
}

// displayController 展示层管理（纯逻辑，不涉及窗口）。
type displayController struct {
	layers map[string]displayLayer
	seq    int64
}

func newDisplayController() *displayController {
	return &displayController{layers: make(map[string]displayLayer)}
}

// Set 写入或覆盖一层展示请求。
func (d *displayController) Set(layer displayLayer) {
	d.seq++
	layer.Order = d.seq
	d.layers[layer.Kind] = layer
}

// Clear 清除指定层。
func (d *displayController) Clear(kind string) {
	delete(d.layers, kind)
}

// Get 读取指定层（不存在或已过期时返回 false）。
func (d *displayController) Get(kind string, nowMS int64) (displayLayer, bool) {
	layer, ok := d.layers[kind]
	if !ok {
		return displayLayer{}, false
	}
	if layer.UntilMS > 0 && nowMS >= layer.UntilMS {
		return displayLayer{}, false
	}
	return layer, true
}

// ClearExpired 清除已过期层。
func (d *displayController) ClearExpired(nowMS int64) {
	for kind, layer := range d.layers {
		if layer.UntilMS > 0 && nowMS >= layer.UntilMS {
			delete(d.layers, kind)
		}
	}
}

// pick 按优先级挑选满足条件的层。
func (d *displayController) pick(nowMS int64, needFrame bool) (displayLayer, bool) {
	var best displayLayer
	found := false
	for _, layer := range d.layers {
		if layer.UntilMS > 0 && nowMS >= layer.UntilMS {
			continue
		}
		if needFrame && layer.Frame == "" {
			continue
		}
		if !needFrame && layer.Label == "" {
			continue
		}
		if !found || layer.Priority > best.Priority || (layer.Priority == best.Priority && layer.Order > best.Order) {
			best = layer
			found = true
		}
	}
	return best, found
}

// ActiveFrame 当前应展示的状态图层。
func (d *displayController) ActiveFrame(nowMS int64) (displayLayer, bool) {
	return d.pick(nowMS, true)
}

// ActiveLabel 当前应展示的状态文字层。
func (d *displayController) ActiveLabel(nowMS int64) (displayLayer, bool) {
	return d.pick(nowMS, false)
}

// Active 是否存在任何活动展示层（驱动状态展示状态）。
func (d *displayController) Active(nowMS int64) bool {
	if _, ok := d.ActiveFrame(nowMS); ok {
		return true
	}
	if _, ok := d.ActiveLabel(nowMS); ok {
		return true
	}
	return false
}

// Reset 清空全部展示层。
func (d *displayController) Reset() {
	d.layers = make(map[string]displayLayer)
}
