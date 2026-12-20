//go:build windows

package desktoppet

// size_panel_windows.go 尺寸设置面板像素渲染与窗口过程。

import (
	"fmt"
	"math"
)

// renderSizePanelPixels 绘制统一风格的尺寸设置面板（直通 alpha 预乘 BGRA）。
func renderSizePanelPixels(p *petWindow) []byte {
	canvas, err := newGdiCanvas(sizePanelWidth, sizePanelHeight)
	if err != nil {
		return nil
	}
	w := float64(sizePanelWidth)
	h := float64(sizePanelHeight)
	// 顶部柔和投影 + 白色磨砂圆角卡片
	canvas.fillRoundRect(1.5, 3.0, w-3, h-4, sizePanelCardRadius,
		argbColor(38, 20, 28, 40))
	canvas.fillRoundRect(1.0, 1.0, w-2, h-4, sizePanelCardRadius,
		argbColor(246, inputBgRed, inputBgGreen, inputBgBlue))
	canvas.strokeRoundRect(1.0, 1.0, w-2, h-4, sizePanelCardRadius, 1,
		argbColor(38, 31, 35, 41))

	family := sharedFontFamily(statusFontCandidates...)
	// 标题 / 当前尺寸
	canvas.drawText(family, true, 14, "桌宠大小",
		argbColor(255, uiFgRed, uiFgGreen, uiFgBlue), sizePad, sizePanelTitleY, alignNear, alignCenter)
	valueText := fmt.Sprintf("%d px", clampPetSize(p.size))
	canvas.drawText(family, true, 13, valueText,
		argbColor(255, sendRed, sendGreen, sendBlue), w-sizePad, sizePanelTitleY, alignFar, alignCenter)

	// 滑轨与已填充段
	trackX, trackEnd, trackY := panelTrackGeometry()
	trackW := trackEnd - trackX
	ratio := p.panelSliderRatio()
	canvas.fillRoundRect(trackX, trackY-sizePanelTrackH/2, trackW, sizePanelTrackH,
		sizePanelTrackH/2, argbColor(255, 228, 233, 240))
	fillW := trackW * ratio
	if fillW > 0.5 {
		canvas.fillRoundRect(trackX, trackY-sizePanelTrackH/2, math.Max(fillW, sizePanelTrackH),
			sizePanelTrackH, sizePanelTrackH/2, argbColor(255, sendRed, sendGreen, sendBlue))
	}
	// 滑块圆点：投影 + 白芯 + 强调蓝描边
	thumbX := trackX + trackW*ratio
	active := p.sizeTracking || p.sizeHoverTrack
	canvas.fillCircle(thumbX, trackY+1.5, sizePanelThumbR+1.5, argbColor(40, 20, 28, 40))
	canvas.fillCircle(thumbX, trackY, sizePanelThumbR+1.0, argbColor(255, 255, 255, 255))
	canvas.strokeCircle(thumbX, trackY, sizePanelThumbR, 2.2, argbColor(255, sendRed, sendGreen, sendBlue))
	if active {
		canvas.fillCircle(thumbX, trackY, 3.0, argbColor(255, sendRed, sendGreen, sendBlue))
	}

	// 提示文案
	canvas.drawText(family, false, 11, "拖动滑块实时调整桌宠大小",
		argbColor(255, 122, 132, 148), sizePad, sizePanelHintY, alignNear, alignCenter)

	// 完成按钮（胶囊）
	btnColor := argbColor(255, sendRed, sendGreen, sendBlue)
	if p.sizeDonePressed {
		btnColor = argbColor(255, sendPressRed, sendPressGreen, sendPressBlue)
	} else if p.sizeDoneHover {
		btnColor = argbColor(255, 34, 170, 255)
	}
	canvas.fillRoundRect(sizePanelButtonX, sizePanelButtonY, sizeButtonWidth, sizeButtonHeight,
		sizeButtonHeight/2, btnColor)
	canvas.drawText(family, true, 13, "完成", argbColor(255, 255, 255, 255),
		sizePanelButtonX+sizeButtonWidth/2, sizePanelButtonY+sizeButtonHeight/2-0.5, alignCenter, alignCenter)
	return premultiplyBGRA(canvas.finish())
}

// renderSizePanel 重绘并提交分层窗口。
func (p *petWindow) renderSizePanel() {
	if p.sizeHwnd == 0 {
		return
	}
	pixels := renderSizePanelPixels(p)
	if pixels == nil {
		return
	}
	updateLayeredARGB(p.sizeHwnd, p.sizeX, p.sizeY, sizePanelWidth, sizePanelHeight, pixels)
}

func decodeClientX(lParam uintptr) int { return int(int16(lParam & 0xFFFF)) }
func decodeClientY(lParam uintptr) int { return int(int16((lParam >> 16) & 0xFFFF)) }

// sizeWndProc 尺寸滑块面板窗口过程（自绘分层窗口，鼠标/键盘交互）。
func sizeWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.sizeHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmLButtonDown:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if panelHitDone(lx, ly) {
			pet.sizeDonePressed = true
			pet.sizeDoneHover = true
			procSetCapture.Call(hwnd)
			pet.renderSizePanel()
			return 0
		}
		pet.sizeDonePressed = false
		if panelHitTrack(lx, ly) {
			pet.sizeTracking = true
			pet.sizeHoverTrack = true
			procSetCapture.Call(hwnd)
			pet.resize(panelSizeForX(lx))
			pet.renderSizePanel()
			return 0
		}
		return 0
	case wmMouseMove:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		changed := false
		if pet.sizeTracking {
			pet.resize(panelSizeForX(lx))
			pet.renderSizePanel()
			return 0
		}
		hoverTrack := panelHitTrack(lx, ly)
		if hoverTrack != pet.sizeHoverTrack {
			pet.sizeHoverTrack = hoverTrack
			changed = true
		}
		hoverDone := panelHitDone(lx, ly)
		if hoverDone != pet.sizeDoneHover && !pet.sizeDonePressed {
			pet.sizeDoneHover = hoverDone
			changed = true
		}
		if changed {
			pet.renderSizePanel()
		}
		return 0
	case wmLButtonUp:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if pet.sizeDonePressed {
			pet.sizeDonePressed = false
			procReleaseCapture.Call()
			if panelHitDone(lx, ly) {
				pet.hideSizePanel()
				return 0
			}
			pet.sizeDoneHover = panelHitDone(lx, ly)
			pet.renderSizePanel()
			return 0
		}
		if pet.sizeTracking {
			pet.sizeTracking = false
			procReleaseCapture.Call()
			pet.sizeHoverTrack = panelHitTrack(lx, ly)
			pet.renderSizePanel()
		}
		return 0
	case wmMouseWheel:
		// 滚轮直接微调尺寸（无需焦点）。
		delta := int16((wParam >> 16) & 0xFFFF)
		step := 8
		if delta < 0 {
			step = -8
		}
		pet.resize(pet.size + step)
		pet.renderSizePanel()
		return 0
	case wmKeyDown:
		switch wParam {
		case vkEscape, vkReturn:
			pet.hideSizePanel()
			return 0
		case vkLeft:
			pet.resize(pet.size - 4)
			pet.renderSizePanel()
			return 0
		case vkRight:
			pet.resize(pet.size + 4)
			pet.renderSizePanel()
			return 0
		case vkHome:
			pet.resize(minPetSize)
			pet.renderSizePanel()
			return 0
		case vkEnd:
			pet.resize(maxPetSize)
			pet.renderSizePanel()
			return 0
		}
		return 0
	case wmActivate:
		// 失焦且不在拖动/按钮按下状态时自动收起。
		if uint16(wParam&0xFFFF) == 0 && !pet.sizeTracking && !pet.sizeDonePressed {
			pet.hideSizePanel()
		}
		return 0
	case wmClose:
		pet.hideSizePanel()
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
