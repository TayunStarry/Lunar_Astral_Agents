//go:build windows

package desktoppet

// input_glass_windows.go 输入条背景层：逐像素 alpha 位图（胶囊 + 圆形发送键）。
//
// 原生窗口区域（SetWindowRgn）只有 1 位掩码，圆角必然是锯齿；Acrylic 又会覆盖
// 圆角并把子控件着色。这里改为「下层分层窗口画抗锯齿底图 + 上层色键透明窗口
// 承载 EDIT」：底图用 3×3 超采样计算覆盖率，边缘平滑，且不影响中文输入法。

import (
	"math"
	"unsafe"
)

// renderInputGlass 按当前尺寸与按下态重绘背景层（尺寸和状态都没变时跳过）。
func (p *petWindow) renderInputGlass() {
	if p.inputBgHwnd == 0 {
		return
	}
	width := p.inputWidth()
	if p.inputGlassW == width && p.inputGlassPressed == p.inputPressed {
		return
	}
	updateLayeredARGB(p.inputBgHwnd, p.inputX, p.inputY, width, inputHeight,
		glassPixels(width, inputHeight, p.inputPressed))
	p.inputGlassW = width
	p.inputGlassPressed = p.inputPressed
}

// glassPixels 生成 BGRA 预乘位图：白色半透明胶囊 + 蓝色圆形发送键。
func glassPixels(width, height int, pressed bool) []byte {
	pixels := make([]byte, width*height*4)
	corner := float64(inputCorner) / 2

	btnX, btnY, btnSize := inputSendRect(width)
	centerX := float64(btnX) + float64(btnSize)/2
	centerY := float64(btnY) + float64(btnSize)/2
	btnRadius := float64(btnSize) / 2

	sendR, sendG, sendB := sendRed, sendGreen, sendBlue
	if pressed {
		sendR, sendG, sendB = sendPressRed, sendPressGreen, sendPressBlue
	}

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5

			alpha := float64(inputAlpha) * roundedCoverage(px, py, width, height, corner)
			r := float64(inputBgRed)
			g := float64(inputBgGreen)
			b := float64(inputBgBlue)

			distance := math.Hypot(px-centerX, py-centerY)
			if btnCoverage := clamp01(btnRadius + 0.5 - distance); btnCoverage > 0 {
				alpha = math.Max(alpha, btnCoverage*255)
				r = r*(1-btnCoverage) + float64(sendR)*btnCoverage
				g = g*(1-btnCoverage) + float64(sendG)*btnCoverage
				b = b*(1-btnCoverage) + float64(sendB)*btnCoverage
				if inSendPlane(px, py, centerX, centerY) {
					r, g, b = 255, 255, 255
				}
			}

			offset := (y*width + x) * 4
			pixels[offset+0] = byte(b * alpha / 255)
			pixels[offset+1] = byte(g * alpha / 255)
			pixels[offset+2] = byte(r * alpha / 255)
			pixels[offset+3] = byte(alpha)
		}
	}
	return pixels
}

// roundedCoverage 3×3 超采样估算胶囊覆盖率（只在圆角处有小于 1 的值）。
func roundedCoverage(px, py float64, width, height int, radius float64) float64 {
	inside := 0.0
	for sy := -1; sy <= 1; sy++ {
		for sx := -1; sx <= 1; sx++ {
			x := px + float64(sx)/3
			y := py + float64(sy)/3
			if x < 0 || y < 0 || x > float64(width) || y > float64(height) {
				continue
			}
			cx := math.Min(math.Max(x, radius), float64(width)-radius)
			cy := math.Min(math.Max(y, radius), float64(height)-radius)
			if math.Hypot(x-cx, y-cy) <= radius {
				inside++
			}
		}
	}
	return inside / 9
}

// inSendPlane 白色纸飞机（两个三角形拼成的箭头）。
func inSendPlane(px, py, centerX, centerY float64) bool {
	return pointInTriangle(px, py, centerX-5, centerY-7, centerX+7, centerY, centerX-5, centerY+7) ||
		pointInTriangle(px, py, centerX-5, centerY-7, centerX-5, centerY+7, centerX-2, centerY)
}

func pointInTriangle(px, py, ax, ay, bx, by, cx, cy float64) bool {
	d1 := (px-bx)*(ay-by) - (ax-bx)*(py-by)
	d2 := (px-cx)*(by-cy) - (bx-cx)*(py-cy)
	d3 := (px-ax)*(cy-ay) - (cx-ax)*(py-ay)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

func clamp01(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

// updateLayeredARGB 把 BGRA 预乘位图提交给分层窗口（含位置与尺寸）。
func updateLayeredARGB(hwnd uintptr, x, y, width, height int, pixels []byte) {
	if hwnd == 0 {
		return
	}
	memDC, _, _ := procCreateCompatibleDC.Call(0)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	info := bitmapInfo{bmiHeader: bitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth:       int32(width),
		biHeight:      int32(-height),
		biPlanes:      1,
		biBitCount:    32,
		biCompression: dibRGBColors,
	}}
	var bits unsafe.Pointer
	bitmap, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&info)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return
	}
	defer procDeleteObject.Call(bitmap)
	procSelectObject.Call(memDC, bitmap)
	copy(unsafe.Slice((*byte)(bits), len(pixels)), pixels)

	src := point{x: 0, y: 0}
	dst := point{x: int32(x), y: int32(y)}
	sizeValue := size{cx: int32(width), cy: int32(height)}
	blend := blendFunction{blendOp: acSrcOver, blendFlags: 0, sourceConstantAlpha: 255, alphaFormat: acSrcAlpha}
	screen, _, _ := procGetDC.Call(0)
	procUpdateLayeredWin.Call(hwnd, screen,
		uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&sizeValue)),
		memDC, uintptr(unsafe.Pointer(&src)), 0,
		uintptr(unsafe.Pointer(&blend)), ulwAlpha)
	procReleaseDC.Call(0, screen)
}
