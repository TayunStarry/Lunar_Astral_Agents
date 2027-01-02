//go:build windows

package desktoppet

// keycap_overlay_windows.go 按键展示状态（modeKeyEcho）的窗口层。
//
// 待机朝向状态下命中 15% 概率的一次按键后，本体图片直接切换为键帽图像，
// 2 秒后行为大脑自动回到待机并恢复常态帧；展示期间不排队、不切换、不叠加窗口。

// syncKeycapBody 把本体图片切换为当前待展示按键对应的键帽图像。
// 仅在 modeKeyEcho 状态下生效；按键未变化时不重绘，避免闪烁。
func (p *petWindow) syncKeycapBody(nowMS int64) {
	if p.brain == nil || p.brain.Mode() != modeKeyEcho || p.keycapDisplay == nil {
		return
	}
	entry, ok := p.keycapDisplay.Current()
	if !ok {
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

// clearKeycapOverlay 离开按键展示状态时清空本体键帽图像。
func (p *petWindow) clearKeycapOverlay() {
	if p.keycapDisplay != nil {
		p.keycapDisplay.Clear()
	}
	p.keycapShown = false
	p.keycapImage = nil
	p.keycapEntry = keycapEntry{}
	p.currentFrame = ""
}

// handleKeycapMessage 处理待机期间键盘钩子投递的按键：
// 仅在待机朝向状态且节流 / 冷却通过时，按 15% 概率展示这一次按下的键 2 秒。
func (p *petWindow) handleKeycapMessage(vk, modifiers uint32) {
	if p.brain == nil || p.keycapDisplay == nil {
		return
	}
	// 用户正在使用文本输入 / 设置面板 / 语音时，不抢注意力。
	if p.inputVisible() || p.settingsVisible() || voiceRunning() {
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
	// OnKeyDown 在消息线程内完成 idle→keyEcho 迁移，立即应用迁移事件（含卸载钩子）。
	p.applyBrainEvents(nowMS, p.brain.TakeEvents())
	entry := keycapEntry{vk: event.vk, modifiers: event.modifiers, atMS: event.atMS}
	p.keycapDisplay.Show(entry)
	p.renderKeycapBody(entry, nowMS)
}
