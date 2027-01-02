//go:build windows

package desktoppet

// settings_panel_windows.go 桌宠设置面板的像素渲染（与商城一致的浅色圆角卡片风格）。

import (
	"fmt"
	"math"
)

var (
	settingsCloseBg      = argbColor(255, 255, 244, 244)
	settingsCloseBgHover = argbColor(255, 255, 235, 235)
	settingsCloseBgPress = argbColor(255, 250, 224, 224)
	settingsCloseBorder  = argbColor(255, 252, 220, 220)
	settingsCloseText    = argbColor(255, 201, 78, 78)
	settingsHoverBg      = argbColor(255, 247, 252, 255)
	settingsActiveBg     = argbColor(255, 245, 251, 255)
	settingsPressedBg    = argbColor(255, 228, 244, 255)
	settingsAccentBorder = argbColor(160, 0, 153, 255)
	settingsHoverBorder  = argbColor(130, 0, 153, 255)
	settingsPillBorder   = argbColor(110, 0, 153, 255)
	settingsTrackBg      = argbColor(255, 226, 233, 242)
	settingsChipText     = argbColor(255, 74, 84, 99)
)

// settingsFunctionMeta 返回快捷功能卡片的标题、图标字、副文案、开关态与状态胶囊文字。
func settingsFunctionMeta(p *petWindow, action string) (title, glyph, subtitle, status string, active bool) {
	switch action {
	case settingsActionText:
		active = p != nil && p.inputVisible()
		if active {
			return "文本对话", "文", "输入条已展开 · 点击收起", "已展开", true
		}
		return "文本对话", "文", "在桌边打开快捷输入框", "已收起", false
	case settingsActionVoice:
		active = voiceRunning()
		if active {
			return "语音通话", "声", "语音通话中 · 点击结束", "通话中", true
		}
		return "语音通话", "声", "和月华开始实时语音", "未开启", false
	case settingsActionCapture:
		return "截屏", "截", "截取当前屏幕并发送给月华", "", false
	case settingsActionChat:
		return "打开聊天", "聊", "打开完整聊天窗口", "", false
	default:
		return "", "?", "", "", false
	}
}

// settingsFunctionPalette 快捷功能图标底托的浅色底与前景色。
func settingsFunctionPalette(action string) (uint32, uint32) {
	switch action {
	case settingsActionText:
		return argbColor(255, 232, 245, 255), argbColor(255, 0, 130, 220)
	case settingsActionVoice:
		return argbColor(255, 238, 236, 255), argbColor(255, 104, 86, 214)
	case settingsActionCapture:
		return argbColor(255, 230, 248, 239), argbColor(255, 28, 150, 100)
	case settingsActionChat:
		return argbColor(255, 255, 243, 224), argbColor(255, 194, 120, 24)
	default:
		return settingsHoverBg, shopTextGrey
	}
}

// renderSettingsPanelPixels 绘制完整设置面板（返回预乘 BGRA）。
func renderSettingsPanelPixels(p *petWindow) []byte {
	if p == nil {
		p = &petWindow{}
	}
	canvas, err := newGdiCanvas(settingsPanelWidth, settingsPanelHeight)
	if err != nil {
		return nil
	}
	family := sharedFontFamily(statusFontCandidates...)
	nowMS := nowMillis()
	sizeValue := clampPetSize(p.size)
	w := float64(settingsPanelWidth)
	h := float64(settingsPanelHeight)

	// 外层柔和投影 + 白色磨砂圆角卡片（与商城一致）。
	canvas.fillRoundRect(2, 4, w-4, h-6, 22, argbColor(34, 20, 28, 40))
	canvas.fillRoundRect(1, 1, w-2, h-4, 22, argbColor(250, inputBgRed, inputBgGreen, inputBgBlue))
	canvas.strokeRoundRect(1, 1, w-2, h-4, 22, 1, argbColor(46, 31, 35, 41))

	// 顶部：标题 / 说明 / 当前尺寸胶囊。
	canvas.drawText(family, true, 19, "月华桌宠", shopTextDark, settingsPanelMargin, 30, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "悬浮窗外观与快捷功能 · 修改即时生效", shopTextGrey,
		settingsPanelMargin, 51, alignNear, alignCenter)

	pill := settingsSizePillRect()
	px, py := float64(pill.x), float64(pill.y)
	pw, ph := float64(pill.w), float64(pill.h)
	canvas.fillRoundRect(px, py, pw, ph, ph/2, shopAccentSoft)
	canvas.strokeRoundRect(px, py, pw, ph, ph/2, 1, settingsPillBorder)
	// 胶囊左侧的小月华徽标：蓝色圆底 + 两只眼睛 + 一条短嘴。
	badgeX, badgeY := px+19, py+ph/2
	canvas.fillCircle(badgeX, badgeY, 9, shopAccent)
	canvas.fillCircle(badgeX-3, badgeY-1.5, 1.4, shopWhite)
	canvas.fillCircle(badgeX+3, badgeY-1.5, 1.4, shopWhite)
	canvas.line(badgeX-2, badgeY+3, badgeX+2, badgeY+3, 1.3, shopWhite)
	canvas.drawText(family, true, 12.5, fmt.Sprintf("当前 %d px", sizeValue), shopAccentDark,
		px+36, badgeY, alignNear, alignCenter)
	canvas.line(settingsPanelMargin, settingsHeaderLineY, w-settingsPanelMargin, settingsHeaderLineY, 1, shopDivider)

	// ===== 尺寸与显示 =====
	canvas.drawText(family, true, 13, "尺寸与显示", shopTextDark, settingsPanelMargin, settingsSizeTitleY, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, fmt.Sprintf("%d – %d px · 自动保存", minPetSize, maxPetSize), shopTextGrey,
		w-settingsPanelMargin, settingsSizeTitleY, alignFar, alignCenter)

	sizeCard := settingsCardRect()
	scx, scy := float64(sizeCard.x), float64(sizeCard.y)
	scw, sch := float64(sizeCard.w), float64(sizeCard.h)
	canvas.fillRoundRect(scx, scy, scw, sch, 16, shopCardBg)
	canvas.strokeRoundRect(scx, scy, scw, sch, 16, 1, shopCardBorder)

	canvas.drawText(family, true, 12.5, "桌宠大小", shopTextDark, scx+18, scy+24, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "拖动即时预览", shopTextGrey, scx+scw-18, scy+24, alignFar, alignCenter)

	// 滑轨与已填充段。
	trackX, trackEnd, trackY := settingsSliderGeometry()
	trackW := trackEnd - trackX
	ratio := settingsSliderRatio(sizeValue)
	canvas.fillRoundRect(trackX, trackY-settingsSliderTrackH/2, trackW, settingsSliderTrackH,
		settingsSliderTrackH/2, settingsTrackBg)
	fillW := trackW * ratio
	if fillW > 0.5 {
		canvas.fillRoundRect(trackX, trackY-settingsSliderTrackH/2, math.Max(fillW, settingsSliderTrackH),
			settingsSliderTrackH, settingsSliderTrackH/2, shopAccent)
	}
	thumbX := trackX + trackW*ratio
	activeThumb := p.settingsSliderTracking || p.settingsHoverSlider
	canvas.fillCircle(thumbX, trackY+1.5, settingsSliderThumbR+1.5, argbColor(38, 20, 28, 40))
	canvas.fillCircle(thumbX, trackY, settingsSliderThumbR+1.0, shopWhite)
	canvas.strokeCircle(thumbX, trackY, settingsSliderThumbR, 2.2, shopAccent)
	if activeThumb {
		canvas.fillCircle(thumbX, trackY, 3.0, shopAccent)
	}

	// 预设尺寸按钮。
	for index, preset := range settingsPresets {
		rect := settingsPresetRect(index)
		x, y, rw, rh := float64(rect.x), float64(rect.y), float64(rect.w), float64(rect.h)
		selected := sizeValue == preset.value
		pressed := p.settingsPressed && p.settingsPressedAction == settingsActionPreset &&
			p.settingsPressedValue == preset.value
		hovered := p.settingsHoverAction == settingsActionPreset && p.settingsHoverValue == preset.value
		bg, border, fg, bold := shopWhite, shopCardBorder, settingsChipText, false
		switch {
		case pressed:
			bg, border, fg, bold = settingsPressedBg, settingsAccentBorder, shopAccentDark, true
		case selected:
			bg, border, fg, bold = shopAccentSoft, settingsAccentBorder, shopAccentDark, true
		case hovered:
			bg, border, fg = shopWhite, settingsHoverBorder, shopAccentDark
		}
		canvas.fillRoundRect(x, y, rw, rh, 9, bg)
		canvas.strokeRoundRect(x, y, rw, rh, 9, 1, border)
		label := fmt.Sprintf("%s %d", preset.label, preset.value)
		canvas.drawText(family, bold, 10.5, label, fg, x+rw/2, y+rh/2-0.5, alignCenter, alignCenter)
	}
	canvas.drawText(family, false, 9.5, "拖动滑块、滚动滚轮或点击预设，松开后自动保存", shopTextGrey,
		scx+18, settingsSizeHintY, alignNear, alignCenter)

	// ===== 快捷功能 =====
	canvas.drawText(family, true, 13, "快捷功能", shopTextDark, settingsPanelMargin, settingsFuncTitleY, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "点击立即执行", shopTextGrey,
		w-settingsPanelMargin, settingsFuncTitleY, alignFar, alignCenter)

	for index, action := range settingsFunctionActions {
		rect := settingsFuncRect(index)
		x, y, rw, rh := float64(rect.x), float64(rect.y), float64(rect.w), float64(rect.h)
		title, glyph, subtitle, status, active := settingsFunctionMeta(p, action)
		pressed := p.settingsPressed && p.settingsPressedAction == action
		hovered := p.settingsHoverAction == action
		bg, border := shopCardBg, shopCardBorder
		switch {
		case pressed:
			bg, border = settingsPressedBg, settingsAccentBorder
		case hovered:
			bg, border = settingsHoverBg, settingsHoverBorder
		case active:
			bg, border = settingsActiveBg, argbColor(120, 0, 153, 255)
		}
		canvas.fillRoundRect(x, y, rw, rh, 14, bg)
		canvas.strokeRoundRect(x, y, rw, rh, 14, 1, border)

		tileBg, tileFg := settingsFunctionPalette(action)
		canvas.fillRoundRect(x+14, y+14, 44, 44, 12, tileBg)
		canvas.drawText(family, true, 17, glyph, tileFg, x+36, y+35.5, alignCenter, alignCenter)

		titleMax := rw - 70 - 12
		if status != "" {
			pillW, pillH := 48.0, 22.0
			pillX, pillY := x+rw-12-pillW, y+13
			titleMax = pillX - (x + 70) - 6
			pillBg, pillBorder, pillFg := shopDisabledBg, shopDisabledBg, shopTextGrey
			if active {
				pillBg, pillBorder, pillFg = shopAccentSoft, settingsPillBorder, shopAccentDark
			}
			canvas.fillRoundRect(pillX, pillY, pillW, pillH, pillH/2, pillBg)
			canvas.strokeRoundRect(pillX, pillY, pillW, pillH, pillH/2, 1, pillBorder)
			canvas.drawText(family, active, 8.8, status, pillFg, pillX+pillW/2, pillY+pillH/2-0.5, alignCenter, alignCenter)
		} else {
			canvas.drawText(family, false, 13, "→", shopTextMuted, x+rw-14, y+36, alignFar, alignCenter)
			titleMax = rw - 70 - 28
		}
		title = fitShopText(canvas, family, true, 12.5, title, titleMax)
		canvas.drawText(family, true, 12.5, title, shopTextDark, x+70, y+23, alignNear, alignCenter)
		subtitle = fitShopText(canvas, family, false, 9.5, subtitle, rw-70-12)
		canvas.drawText(family, false, 9.5, subtitle, shopTextGrey, x+70, y+43, alignNear, alignCenter)
	}

	// ===== 窗口 =====
	canvas.drawText(family, true, 13, "窗口", shopTextDark, settingsPanelMargin, settingsWindowTitleY, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "关闭后保留当前设置", shopTextGrey,
		w-settingsPanelMargin, settingsWindowTitleY, alignFar, alignCenter)
	winCard := settingsWindowCardRect()
	wcx, wcy := float64(winCard.x), float64(winCard.y)
	wcw, wch := float64(winCard.w), float64(winCard.h)
	canvas.fillRoundRect(wcx, wcy, wcw, wch, 14, shopCardBg)
	canvas.strokeRoundRect(wcx, wcy, wcw, wch, 14, 1, shopCardBorder)
	canvas.drawText(family, true, 12.5, "关闭悬浮窗", shopTextDark, wcx+18, wcy+21, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "隐藏桌宠与小摊，下次启动仍保留已保存的设置", shopTextGrey,
		wcx+18, wcy+41, alignNear, alignCenter)

	closeBtn := settingsCloseButtonRect()
	cbx, cby, cbw, cbh := float64(closeBtn.x), float64(closeBtn.y), float64(closeBtn.w), float64(closeBtn.h)
	closePressed := p.settingsPressed && p.settingsPressedAction == settingsActionCloseWindow
	closeHovered := p.settingsHoverAction == settingsActionCloseWindow
	closeBg, closeBorder := settingsCloseBg, settingsCloseBorder
	switch {
	case closePressed:
		closeBg, closeBorder = settingsCloseBgPress, argbColor(200, 235, 110, 110)
	case closeHovered:
		closeBg, closeBorder = settingsCloseBgHover, argbColor(190, 235, 110, 110)
	}
	canvas.fillRoundRect(cbx, cby, cbw, cbh, 9, closeBg)
	canvas.strokeRoundRect(cbx, cby, cbw, cbh, 9, 1, closeBorder)
	canvas.drawText(family, true, 11.5, "关闭", settingsCloseText, cbx+cbw/2, cby+cbh/2-0.5, alignCenter, alignCenter)

	// ===== 底部：toast 或使用提示 =====
	footerY := float64(settingsFooterY)
	toastActive := p.settingsToast != "" && (p.settingsToastUntilMS == 0 || nowMS < p.settingsToastUntilMS)
	if toastActive {
		canvas.fillCircle(settingsPanelMargin+4, footerY, 3, shopAccent)
		toast := fitShopText(canvas, family, true, 10.5, p.settingsToast, w-2*settingsPanelMargin-20)
		canvas.drawText(family, true, 10.5, toast, shopAccentDark, settingsPanelMargin+14, footerY, alignNear, alignCenter)
	} else {
		canvas.drawText(family, false, 10, "设置即时生效 · 自动保存在本机", shopTextGrey,
			settingsPanelMargin, footerY, alignNear, alignCenter)
		canvas.drawText(family, false, 9.5, "拖动空白处移动 · 30 秒无操作自动收起", shopTextMuted,
			w-settingsPanelMargin, footerY, alignFar, alignCenter)
	}

	return premultiplyBGRA(canvas.finish())
}

// renderSettingsPanel 重绘并提交设置面板分层窗口。
func (p *petWindow) renderSettingsPanel() {
	if p == nil || p.settingsHwnd == 0 {
		return
	}
	pixels := renderSettingsPanelPixels(p)
	if pixels == nil {
		return
	}
	p.settingsSignature = p.settingsRenderSignature()
	updateLayeredARGB(p.settingsHwnd, p.settingsX, p.settingsY, settingsPanelWidth, settingsPanelHeight, pixels)
}

// settingsRenderSignature 用于窗口节拍检测输入/语音/尺寸等外部状态变化，按需重绘。
func (p *petWindow) settingsRenderSignature() string {
	return fmt.Sprintf("%d|%t|%t|%s",
		clampPetSize(p.size), p.inputVisible(), voiceRunning(), p.settingsToast)
}
