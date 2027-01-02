package desktoppet

import "math"

// settings_layout.go 桌宠设置面板的纯几何布局、命中测试与位置/自动收起规则
// （不依赖窗口系统，便于单元测试）。
//
// 布局（540×620，与商城同风格）：
//   - 顶部：标题 + 说明 + 当前尺寸胶囊；
//   - 尺寸卡片：滑块 + 4 个预设尺寸 + 提示；
//   - 快捷功能：2×2 功能卡片（文本对话 / 语音通话 / 截屏 / 打开聊天）；
//   - 窗口卡片：关闭悬浮窗按钮；
//   - 底部：操作 toast 或使用提示。

// 设置面板动作标识。
const (
	settingsActionSlider      = "slider"
	settingsActionPreset      = "preset"
	settingsActionText        = "text"
	settingsActionVoice       = "voice"
	settingsActionCapture     = "capture"
	settingsActionChat        = "chat"
	settingsActionCloseWindow = "close_window"
)

// settingsRect 面板客户区矩形。
type settingsRect struct {
	x, y, w, h int
}

// contains 判断客户区坐标是否落在矩形内。
func (r settingsRect) contains(px, py int) bool {
	return px >= r.x && px < r.x+r.w && py >= r.y && py < r.y+r.h
}

// settingsPreset 尺寸预设。
type settingsPreset struct {
	label string
	value int
}

// settingsPresets 尺寸预设列表（覆盖小 / 标准 / 舒适 / 大号）。
var settingsPresets = []settingsPreset{
	{label: "迷你", value: 120},
	{label: "标准", value: defaultPetSize},
	{label: "舒适", value: 220},
	{label: "大号", value: 288},
}

// 面板布局常量（逻辑像素）。
const (
	settingsPanelWidth  = 540
	settingsPanelHeight = 620
	settingsPanelMargin = 22
	settingsHeaderLineY = 72

	settingsSizePillW = 152
	settingsSizePillH = 34
	settingsSizePillY = 18

	settingsSizeTitleY   = 94
	settingsSizeCardY    = 106
	settingsSizeCardH    = 146
	settingsSizeSliderY  = 164
	settingsSliderTrackH = 6
	settingsSliderThumbR = 9.5
	settingsPresetY      = 190
	settingsPresetH      = 30
	settingsPresetGap    = 8
	settingsSizeHintY    = 236

	settingsFuncTitleY = 278
	settingsFuncGridY  = 292
	settingsFuncTileW  = 242
	settingsFuncTileH  = 72
	settingsFuncGapX   = 12
	settingsFuncGapY   = 10

	settingsWindowTitleY = 474
	settingsWindowCardY  = 488
	settingsWindowCardH  = 62
	settingsCloseBtnW    = 76
	settingsCloseBtnH    = 32

	settingsFooterY = 592

	settingsToastMS        = 2800
	settingsIdleCollapseMS = 30000
)

// settingsCardRect 尺寸卡片矩形。
func settingsCardRect() settingsRect {
	return settingsRect{x: settingsPanelMargin, y: settingsSizeCardY, w: settingsPanelWidth - 2*settingsPanelMargin, h: settingsSizeCardH}
}

// settingsSizePillRect 顶部当前尺寸胶囊矩形。
func settingsSizePillRect() settingsRect {
	return settingsRect{
		x: settingsPanelWidth - settingsPanelMargin - settingsSizePillW,
		y: settingsSizePillY,
		w: settingsSizePillW,
		h: settingsSizePillH,
	}
}

// settingsSliderGeometry 返回滑轨起止 x 与中心 y。
func settingsSliderGeometry() (float64, float64, float64) {
	card := settingsCardRect()
	return float64(card.x + 18), float64(card.x + card.w - 18), float64(settingsSizeSliderY)
}

// settingsSliderRatio 当前尺寸在滑块区间中的比例。
func settingsSliderRatio(sizeValue int) float64 {
	return float64(clampPetSize(sizeValue)-minPetSize) / float64(maxPetSize-minPetSize)
}

// settingsSizeForX 根据鼠标横坐标映射桌宠尺寸。
func settingsSizeForX(lx int) int {
	trackX, trackEnd, _ := settingsSliderGeometry()
	ratio := (float64(lx) - trackX) / (trackEnd - trackX)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return clampPetSize(minPetSize + int(math.Round(ratio*float64(maxPetSize-minPetSize))))
}

// settingsPointInSlider 判断客户区坐标是否落在滑块热区内。
func settingsPointInSlider(px, py int) bool {
	trackX, trackEnd, trackY := settingsSliderGeometry()
	fx, fy := float64(px), float64(py)
	return fx >= trackX-12 && fx <= trackEnd+12 && fy >= trackY-18 && fy <= trackY+18
}

// settingsPresetRect 第 index 个预设尺寸按钮的矩形。
func settingsPresetRect(index int) settingsRect {
	card := settingsCardRect()
	innerX := card.x + 18
	innerW := card.w - 36
	w := (innerW - (len(settingsPresets)-1)*settingsPresetGap) / len(settingsPresets)
	return settingsRect{
		x: innerX + index*(w+settingsPresetGap),
		y: settingsPresetY,
		w: w,
		h: settingsPresetH,
	}
}

// settingsFunctionActions 快捷功能顺序（与 2×2 卡片布局一一对应）。
var settingsFunctionActions = []string{
	settingsActionText,
	settingsActionVoice,
	settingsActionCapture,
	settingsActionChat,
}

// settingsFuncRect 第 index 张快捷功能卡片矩形。
func settingsFuncRect(index int) settingsRect {
	col := index % 2
	row := index / 2
	return settingsRect{
		x: settingsPanelMargin + col*(settingsFuncTileW+settingsFuncGapX),
		y: settingsFuncGridY + row*(settingsFuncTileH+settingsFuncGapY),
		w: settingsFuncTileW,
		h: settingsFuncTileH,
	}
}

// settingsWindowCardRect 窗口卡片矩形。
func settingsWindowCardRect() settingsRect {
	return settingsRect{x: settingsPanelMargin, y: settingsWindowCardY, w: settingsPanelWidth - 2*settingsPanelMargin, h: settingsWindowCardH}
}

// settingsCloseButtonRect 关闭悬浮窗按钮矩形。
func settingsCloseButtonRect() settingsRect {
	card := settingsWindowCardRect()
	return settingsRect{
		x: card.x + card.w - 16 - settingsCloseBtnW,
		y: card.y + (card.h-settingsCloseBtnH)/2,
		w: settingsCloseBtnW,
		h: settingsCloseBtnH,
	}
}

// settingsHit 面板命中结果：动作与附带数值（预设尺寸）。
type settingsHit struct {
	action string
	value  int
}

// settingsHitTest 检测面板坐标命中的控件；未命中返回 ok=false（用于拖拽面板）。
func settingsHitTest(px, py int) (settingsHit, bool) {
	if settingsPointInSlider(px, py) {
		return settingsHit{action: settingsActionSlider}, true
	}
	for index, preset := range settingsPresets {
		if settingsPresetRect(index).contains(px, py) {
			return settingsHit{action: settingsActionPreset, value: preset.value}, true
		}
	}
	for index, action := range settingsFunctionActions {
		if settingsFuncRect(index).contains(px, py) {
			return settingsHit{action: action}, true
		}
	}
	if settingsCloseButtonRect().contains(px, py) {
		return settingsHit{action: settingsActionCloseWindow}, true
	}
	return settingsHit{}, false
}

// settingsPanelPosForPet 计算设置面板的初始屏幕位置：优先放在月华右侧，
// 放不下改放左侧；垂直方向与月华中心对齐，并夹紧在屏幕 8px 边距内。
func settingsPanelPosForPet(petX, petY, petSize, screenW, screenH int) (int, int) {
	const margin = 8
	const gap = 14
	x := petX + petSize + gap
	if x+settingsPanelWidth > screenW-margin {
		x = petX - gap - settingsPanelWidth
	}
	maxX := screenW - settingsPanelWidth - margin
	if maxX < margin {
		maxX = margin
	}
	if x < margin {
		x = margin
	}
	if x > maxX {
		x = maxX
	}
	y := petY + (petSize-settingsPanelHeight)/2
	maxY := screenH - settingsPanelHeight - margin
	if maxY < margin {
		maxY = margin
	}
	if y < margin {
		y = margin
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

// clampSettingsPosition 把面板拖动位置约束在屏幕内。
func clampSettingsPosition(x, y, screenW, screenH int) (int, int) {
	const margin = 8
	maxX := screenW - settingsPanelWidth - margin
	if maxX < margin {
		maxX = margin
	}
	maxY := screenH - settingsPanelHeight - margin
	if maxY < margin {
		maxY = margin
	}
	if x < margin {
		x = margin
	}
	if x > maxX {
		x = maxX
	}
	if y < margin {
		y = margin
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

// settingsShouldAutoCollapse 面板在无操作达到 settingsIdleCollapseMS（30 秒）后自动收起。
func settingsShouldAutoCollapse(nowMS, lastInteractMS int64, visible, interacting bool) bool {
	if !visible || interacting || lastInteractMS <= 0 {
		return false
	}
	return nowMS-lastInteractMS >= settingsIdleCollapseMS
}
