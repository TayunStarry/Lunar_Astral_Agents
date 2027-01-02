//go:build windows

package desktoppet

// stall_window_windows.go 桌面常驻悬浮小摊图标：点击展开/收起小卖铺，拖拽移动整间小卖铺位置。

import (
	"fmt"
	"image"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

// registerStallClass 注册悬浮小摊分层窗口类（进程内只注册一次）。
func registerStallClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if stallClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(stallClassName)
	stallWndProcCallback = syscall.NewCallback(stallWndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	cls := wndClassEx{
		lpfnWndProc:   stallWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册悬浮小摊窗口类失败: %v", callErr)
	}
	stallClassAtom = atom
	return nil
}

// ensureStallWindow 创建并显示常驻桌面悬浮小摊图标；位置优先沿用上次保存的小摊坐标，否则放在桌宠左侧。
func (p *petWindow) ensureStallWindow() error {
	if err := registerStallClass(); err != nil {
		return err
	}
	if p.stallHwnd == 0 {
		hInstance, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString(stallClassName)
		title, _ := syscall.UTF16PtrFromString(stallWindowTitle)
		hwnd, _, callErr := procCreateWindowExW.Call(
			uintptr(wsExTopmost|wsExToolWindow|wsExLayered),
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(title)),
			uintptr(wsPopup),
			0, 0, stallIconSize, stallIconSize, 0, 0, hInstance, 0,
		)
		if hwnd == 0 {
			return fmt.Errorf("创建悬浮小摊窗口失败: %v", callErr)
		}
		p.stallHwnd = hwnd
	}
	if !p.stallReady {
		x, y := p.initialStallPos()
		p.stallX, p.stallY = clampStallPosition(x, y)
		p.stallReady = true
		petstate.SetShopPos(p.stallX, p.stallY)
	}
	p.renderStall()
	procShowWindow.Call(p.stallHwnd, swShowNoActivate)
	return nil
}

// initialStallPos 小摊初始位置：有保存坐标则沿用，否则放在桌宠左侧（放不下改右侧）并贴近桌宠底部。
func (p *petWindow) initialStallPos() (int, int) {
	if x, y, ok := petstate.ShopPos(); ok {
		return x, y
	}
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	x := p.x - stallIconSize - 18
	if x < 8 {
		x = p.x + p.size + 18
	}
	y := p.y + p.size - stallIconSize + 6
	return clampStallPositionTo(screenW, screenH, x, y)
}

// clampStallPosition 把小摊图标位置约束在当前屏幕内。
func clampStallPosition(x, y int) (int, int) {
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	return clampStallPositionTo(screenW, screenH, x, y)
}

// renderStall 绘制悬浮小摊图标：含遮阳棚、柜台、迷你食物与“币”招牌，展开时外圈高亮，有库存时右上角显示份数角标。
func (p *petWindow) renderStall() {
	if p.stallHwnd == 0 {
		return
	}
	snap := petstate.Snapshot(time.Now())
	pixels := renderStallPixels(p.shopVisible(), p.stallPressed, snap.TotalInventory())
	if pixels == nil {
		return
	}
	p.stallVersion = snap.Version
	updateLayeredARGB(p.stallHwnd, p.stallX, p.stallY, stallIconSize, stallIconSize, pixels)
}

// syncStallWindow 状态版本变化时刷新小摊图标上的库存角标。
func (p *petWindow) syncStallWindow() {
	if p.stallHwnd == 0 {
		return
	}
	if petstate.Version() != p.stallVersion {
		p.renderStall()
	}
}

// renderStallPixels 绘制 84×84 悬浮小摊图标（预乘 BGRA）。
// 主体使用嵌入的圆形暖色小摊 WebP 徽章：展开时外圈蓝色光圈高亮，按下时徽章下沉并压暗，
// 有库存时右上角叠加动态份数角标；资源加载失败时回落为简化矢量小摊。
func renderStallPixels(expanded, pressed bool, totalStock int) []byte {
	canvas, err := newGdiCanvas(stallIconSize, stallIconSize)
	if err != nil {
		return nil
	}
	family := sharedFontFamily(statusFontCandidates...)
	const (
		centerX = 42.0
		centerY = 41.0
		artX    = 7
		artY    = 6
	)

	if expanded {
		// 展开状态：柔和蓝色外发光 + 清晰蓝色外环，让圆形徽章像被点亮一样浮起。
		canvas.fillCircle(centerX, centerY, 40.5, argbColor(38, 54, 150, 255))
		canvas.strokeCircle(centerX, centerY, 37.6, 2.2, argbColor(235, 38, 132, 255))
	}

	// 底部柔和投影（按下时更贴近桌面）。
	shadowW, shadowY, shadowAlpha := 24.0, 77.2, uint8(74)
	if pressed {
		shadowW, shadowY, shadowAlpha = 22.0, 77.6, 56
	}
	canvas.fillEllipse(centerX, shadowY, shadowW, 3.8, argbColor(shadowAlpha, 72, 52, 34))

	icon := loadStallIcon(stallArtSize)
	if icon == nil {
		paintStallFallback(canvas, family)
	}
	base := canvas.finish()

	if icon != nil {
		art := icon
		offsetY := artY
		if pressed {
			art = dimNRGBA(icon, 0.80)
			offsetY = artY + 1
		}
		compositeNRGBAOverBGRA(base, stallIconSize, stallIconSize, art, artX, offsetY)
	}

	if totalStock > 0 {
		if badge := renderStallBadgePixels(totalStock, family); badge != nil {
			compositeNRGBAOverBGRA(base, stallIconSize, stallIconSize, badge, 54, 1)
		}
	}
	return premultiplyBGRA(base)
}

// paintStallFallback 在小摊 WebP 资源不可用时绘制简化矢量小摊，保证悬浮入口仍可辨认。
func paintStallFallback(canvas *gdiCanvas, family uintptr) {
	canvas.fillCircle(42, 41, 35, argbColor(255, 250, 236, 214))
	canvas.strokeCircle(42, 41, 34.4, 1.5, argbColor(255, 201, 160, 108))
	// 蓝白条纹遮阳棚。
	for i := 0; i < 5; i++ {
		color := shopAccent
		if i%2 == 1 {
			color = argbColor(255, 255, 250, 238)
		}
		x := 16.5 + float64(i)*10.2
		canvas.fillRoundRect(x, 25, 10.4, 10, 2.5, color)
	}
	// 木色柜台与浅色招牌。
	canvas.fillRoundRect(18, 38, 48, 25, 6, argbColor(255, 226, 184, 130))
	canvas.strokeRoundRect(18, 38, 48, 25, 6, 1.2, argbColor(255, 160, 112, 66))
	canvas.fillRoundRect(24, 47, 36, 9, 4.5, argbColor(255, 255, 255, 255))
	if family != 0 {
		canvas.drawText(family, true, 6.2, "小卖铺", shopAccent, 42, 51.5, alignCenter, alignCenter)
	}
}

// renderStallBadgePixels 绘制右上角库存份数角标（透明底 NRGBA，30×30 内绘制圆形角标）。
func renderStallBadgePixels(totalStock int, family uintptr) *image.NRGBA {
	if totalStock <= 0 {
		return nil
	}
	label := strconv.Itoa(totalStock)
	if totalStock > 99 {
		label = "99+"
	}
	canvas, err := newGdiCanvas(stallBadgeCanvasSize, stallBadgeCanvasSize)
	if err != nil {
		return nil
	}
	const c = 15.0
	canvas.fillCircle(c, c, 11.0, argbColor(255, 242, 82, 98))
	canvas.strokeCircle(c, c, 10.4, 1.7, shopWhite)
	canvas.fillEllipse(10.2, 9.6, 3.0, 1.8, argbColor(46, 255, 255, 255))
	if family != 0 {
		fontSize := 10.4
		switch {
		case len(label) >= 3:
			fontSize = 7.6
		case len(label) >= 2:
			fontSize = 8.8
		}
		canvas.drawText(family, true, fontSize, label, shopWhite, c, c-0.4, alignCenter, alignCenter)
	}
	return bgraToNRGBA(canvas.finish(), stallBadgeCanvasSize, stallBadgeCanvasSize)
}

// dimNRGBA 返回压暗后的图标副本（保留原透明通道），用于按下态。
func dimNRGBA(src *image.NRGBA, factor float64) *image.NRGBA {
	out := image.NewNRGBA(src.Bounds())
	copy(out.Pix, src.Pix)
	for i := 0; i+3 < len(out.Pix); i += 4 {
		out.Pix[i] = byte(float64(out.Pix[i])*factor + 0.5)
		out.Pix[i+1] = byte(float64(out.Pix[i+1])*factor + 0.5)
		out.Pix[i+2] = byte(float64(out.Pix[i+2])*factor + 0.5)
	}
	return out
}

// bgraToNRGBA 把直通 alpha 的 BGRA 像素转换为 NRGBA。
func bgraToNRGBA(bgra []byte, w, h int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i+3 < len(bgra) && i+3 < len(out.Pix); i += 4 {
		out.Pix[i+0] = bgra[i+2]
		out.Pix[i+1] = bgra[i+1]
		out.Pix[i+2] = bgra[i+0]
		out.Pix[i+3] = bgra[i+3]
	}
	return out
}

// ==== 小摊窗口过程 ====

func stallWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.stallHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmSetCursor:
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		procSetCursor.Call(cursor)
		return 1
	case wmLButtonDown:
		pet.stallPressed = true
		pet.stallDragMoved = false
		pet.stallDragStartX = pet.stallX
		pet.stallDragStartY = pet.stallY
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		pet.stallDragCursorX = int(pt.x)
		pet.stallDragCursorY = int(pt.y)
		procSetCapture.Call(hwnd)
		pet.renderStall()
		return 0
	case wmMouseMove:
		if pet.stallPressed {
			var pt point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			dx := int(pt.x) - pet.stallDragCursorX
			dy := int(pt.y) - pet.stallDragCursorY
			if !pet.stallDragMoved && (absInt(dx) > shopStallDragLimit || absInt(dy) > shopStallDragLimit) {
				pet.stallDragMoved = true
			}
			if pet.stallDragMoved {
				nx, ny := clampStallPosition(pet.stallDragStartX+dx, pet.stallDragStartY+dy)
				if nx != pet.stallX || ny != pet.stallY {
					pet.stallX, pet.stallY = nx, ny
					pet.repositionShopWindows()
					pet.touchShopActivity(nowMillis())
				}
			}
		}
		return 0
	case wmLButtonUp:
		if !pet.stallPressed {
			return 0
		}
		moved := pet.stallDragMoved
		pet.stallPressed = false
		pet.stallDragMoved = false
		procReleaseCapture.Call()
		if moved {
			petstate.SetShopPos(pet.stallX, pet.stallY)
			pet.renderStall()
			return 0
		}
		pet.renderStall()
		pet.toggleShop()
		return 0
	case wmCaptureChanged:
		// 失去鼠标捕获（如切走窗口）时复位按下态，避免小摊一直停在暗色按下外观。
		if pet.stallPressed {
			pet.stallPressed = false
			pet.stallDragMoved = false
			pet.renderStall()
		}
		return 0
	case wmDestroy:
		if pet.stallHwnd == hwnd {
			pet.stallHwnd = 0
		}
		pet.stallPressed = false
		pet.stallDragMoved = false
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
