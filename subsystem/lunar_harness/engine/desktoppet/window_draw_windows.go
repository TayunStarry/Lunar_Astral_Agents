//go:build windows

package desktoppet

// window_draw_windows.go 分层窗口表面初始化、贴帧绘制、移动与缩放。

import (
	"image"
	"unsafe"
)

// ==== 分层窗口绘制 ====

func (p *petWindow) initSurface() {
	if p.hdcMem != 0 {
		p.releaseSurface()
	}
	screenDC, _, _ := procGetDC.Call(0)
	hdcMem, _, _ := procCreateCompatibleDC.Call(screenDC)
	procReleaseDC.Call(0, screenDC)

	bmi := bitmapInfo{}
	bmi.bmiHeader.biSize = uint32(unsafe.Sizeof(bmi.bmiHeader))
	bmi.bmiHeader.biWidth = int32(p.size)
	bmi.bmiHeader.biHeight = -int32(p.size) // 自上而下
	bmi.bmiHeader.biPlanes = 1
	bmi.bmiHeader.biBitCount = 32
	bmi.bmiHeader.biCompression = 0 // BI_RGB

	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(hdcMem, uintptr(unsafe.Pointer(&bmi)), dibRGBColors,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	oldBitmap, _, _ := procSelectObject.Call(hdcMem, hbmp)

	p.hdcMem = hdcMem
	p.hbmp = hbmp
	p.bits = bits
	p.oldBitmap = oldBitmap
}

func (p *petWindow) releaseSurface() {
	if p.hdcMem != 0 {
		if p.oldBitmap != 0 {
			procSelectObject.Call(p.hdcMem, p.oldBitmap)
		}
		if p.hbmp != 0 {
			procDeleteObject.Call(p.hbmp)
		}
		procDeleteDC.Call(p.hdcMem)
	}
	p.hdcMem = 0
	p.hbmp = 0
	p.bits = nil
	p.oldBitmap = 0
}

func (p *petWindow) release() {
	if p.hwnd != 0 {
		procKillTimer.Call(p.hwnd, 1)
	}
	p.releaseSurface()
}

// setFrame 切换并绘制人物 / 状态帧；帧名相同且当前不是键帽状态则跳过。
func (p *petWindow) setFrame(name string) {
	if name == "" || (name == p.currentFrame && !p.keycapShown) {
		return
	}
	// 登记为动画的资源走统一异步解码：不在窗口线程整段解码大体积动画 WebP。
	if _, ok := loadAgentManifest().Animations[name]; ok {
		p.showFrame(nowMillis(), name)
		return
	}
	img, err := loadPetFrame(name, p.size)
	if err != nil {
		return
	}
	p.setFrameImage(name, img)
}

// setFrameImage 直接使用已加载好的 RGBA 帧（动画 WebP 帧 / 静态帧共用），按帧键去重。
func (p *petWindow) setFrameImage(name string, img *image.RGBA) {
	if name == "" || img == nil || (name == p.currentFrame && !p.keycapShown) {
		return
	}
	p.currentFrame = name
	p.keycapShown = false
	p.keycapImage = nil
	p.blit(img)
}

// blit 把缩放后的 RGBA 图像写入分层窗口表面（预乘 BGRA），并叠加当前交互动效。
func (p *petWindow) blit(img *image.RGBA) {
	p.blitAt(img, nowMillis())
}

// redrawCurrentFrame 按当前外观（键帽状态或人物 / 状态帧）重绘一次。
func (p *petWindow) redrawCurrentFrame(nowMS int64) {
	var img *image.RGBA
	if p.keycapShown && p.keycapImage != nil {
		img = p.keycapImage
	} else {
		name := p.currentFrame
		if name == "" {
			viewIdx := 0
			if p.brain != nil {
				viewIdx = p.brain.ViewIdx()
			}
			name = idleViews[viewIdx].frame
		}
		loaded, ok := lookupFrameByKey(name, p.size)
		if !ok {
			return
		}
		p.currentFrame = name
		img = loaded
	}
	if p.bits == nil {
		p.initSurface()
	}
	if p.bits == nil {
		return
	}
	p.blitAt(img, nowMS)
}

// blitAt 在指定时间点重绘（粒子按 nowMS 采样）。
func (p *petWindow) blitAt(img *image.RGBA, nowMS int64) {
	if p.bits == nil {
		p.initSurface()
		if p.bits == nil {
			return
		}
	}
	sizeValue := p.size
	buf := unsafe.Slice((*byte)(p.bits), sizeValue*sizeValue*4)
	for i := range buf {
		buf[i] = 0
	}
	for y := 0; y < sizeValue; y++ {
		srcRow := y * img.Stride
		dstRow := y * sizeValue * 4
		for x := 0; x < sizeValue; x++ {
			si := srcRow + x*4
			di := dstRow + x*4
			a := uint16(img.Pix[si+3])
			if a == 0 {
				continue
			}
			buf[di] = uint8(uint16(img.Pix[si+2]) * a / 255)
			buf[di+1] = uint8(uint16(img.Pix[si+1]) * a / 255)
			buf[di+2] = uint8(uint16(img.Pix[si]) * a / 255)
			buf[di+3] = uint8(a)
		}
	}
	// 按键展示状态直接在 syncFrame 中把本体图片切换为键帽；此处仅渲染后续交互动效。
	if p.effects != nil && nowMS > 0 {
		p.effects.renderPremul(buf, sizeValue, nowMS)
	}
	screenDC, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screenDC)
	dst := point{x: int32(p.x), y: int32(p.y)}
	sz := size{cx: int32(sizeValue), cy: int32(sizeValue)}
	src := point{x: 0, y: 0}
	blend := blendFunction{blendOp: acSrcOver, sourceConstantAlpha: 255, alphaFormat: acSrcAlpha}
	procUpdateLayeredWin.Call(p.hwnd, screenDC,
		uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&sz)),
		p.hdcMem, uintptr(unsafe.Pointer(&src)), 0,
		uintptr(unsafe.Pointer(&blend)), ulwAlpha)
}

// moveTo 移动窗口并同步坐标。
func (p *petWindow) moveTo(x, y int) {
	x, y = clampPetPosition(x, y, p.size)
	p.x, p.y = x, y
	procSetWindowPos.Call(p.hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(p.size), uintptr(p.size),
		uintptr(0x0001|0x0010)) // NOSIZE | NOACTIVATE
	p.positionInputBar()
	p.positionStatus()
}

// resize 更换精灵尺寸并重绘当前帧。
func (p *petWindow) resize(sizeValue int) {
	sizeValue = clampPetSize(sizeValue)
	if sizeValue == p.size {
		return
	}
	previous := p.currentFrame
	wasKeycap := p.keycapShown
	p.size = sizeValue
	resetAnimatedFrameCache()
	// 新尺寸下后台预热待机静态帧、点击动画与全部行走方向动画。
	go warmDesktopPetUI(sizeValue)
	p.currentFrame = ""
	p.keycapShown = false
	p.keycapImage = nil
	p.initSurface()
	p.layoutInputBar()
	p.moveTo(p.x, p.y)
	if wasKeycap {
		p.syncKeycapBody(nowMillis())
		if p.keycapShown {
			return
		}
	}
	if previous != "" {
		if img, ok := lookupFrameByKey(previous, p.size); ok {
			p.currentFrame = previous
			p.blit(img)
			return
		}
	}
	viewIdx := 0
	if p.brain != nil {
		viewIdx = p.brain.ViewIdx()
	}
	p.setFrame(idleViews[viewIdx].frame)
}
