//go:build windows

package desktoppet

// keycap_overlay_windows.go 按键展示状态（modeKeyEcho）的窗口层。
//
// 按键展示与朝向、状态展示并列，是桌宠本体的一种外观状态：
//   - 进入该状态时，本体图片直接切换为键帽图像（不再叠加在人物画面上）；
//   - 一次只显示一个按键，连续输入进入队列，每 keycapSwitchMS 切换一次；
//   - 不创建任何额外窗口或角色，离开状态即恢复常态帧。

// tickKeycap 推进按键展示队列（每 keycapSwitchMS 切换一个），返回当前是否有按键展示。
func (p *petWindow) tickKeycap(nowMS int64) bool {
	if p.keycapDisplay == nil {
		return false
	}
	_, _, visible := p.keycapDisplay.Tick(nowMS)
	return visible
}

// syncKeycapBody 把本体图片切换为当前待展示按键对应的键帽图像。
// 仅在 modeKeyEcho 状态下生效；按键未变化时不重绘，避免闪烁。
func (p *petWindow) syncKeycapBody(nowMS int64) {
	if p.brain == nil || p.brain.Mode() != modeKeyEcho || p.keycapDisplay == nil {
		return
	}
	entry, _, visible := p.keycapDisplay.Tick(nowMS)
	if !visible {
		return
	}
	if p.keycapShown && p.keycapEntry.vk == entry.vk && p.keycapEntry.modifiers == entry.modifiers &&
		p.keycapImage != nil && p.keycapImage.Bounds().Dx() == p.size {
		return
	}
	p.renderKeycapBody(entry, nowMS)
}

// renderKeycapBody 渲染指定按键的本体图像并直接切换本体画面。
func (p *petWindow) renderKeycapBody(entry keycapEntry, nowMS int64) {
	img := keycapRender.bodyImageFor(entry.vk, entry.modifiers, p.size)
	if img == nil {
		return
	}
	p.keycapEntry = entry
	p.keycapImage = img
	p.keycapShown = true
	p.currentFrame = ""
	p.blitAt(img, nowMS)
}

// clearKeycapOverlay 离开按键展示状态时清空队列与本体键帽图像。
func (p *petWindow) clearKeycapOverlay() {
	if p.keycapDisplay != nil {
		p.keycapDisplay.Clear()
	}
	p.keycapShown = false
	p.keycapImage = nil
	p.keycapEntry = keycapEntry{}
	p.currentFrame = ""
}

// handleKeycapMessage 处理键盘钩子投递的按键：入队，首个按键立即显示，其余按节奏切换。
func (p *petWindow) handleKeycapMessage(vk, modifiers uint32) {
	if p.brain == nil || p.keycapDisplay == nil {
		return
	}
	if !keycapRender.hasVK(vk) {
		return
	}
	nowMS := nowMillis()
	event, ok := p.brain.OnKeyDown(nowMS, vk, modifiers)
	if !ok {
		return
	}
	p.keycapDisplay.Push(event.vk, event.modifiers, nowMS)
	p.syncKeycapBody(nowMS)
}
