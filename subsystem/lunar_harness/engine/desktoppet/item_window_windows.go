//go:build windows

package desktoppet

// item_window_windows.go 地面食物 / 饮料物品窗口。
//
// 每件物品是一个独立的小型分层置顶窗口：可被鼠标拖拽；拖到桌宠身上立即投喂
// （增加心情值并展示匹配状态图），否则停留在原处，由桌宠下一次移动自动追踪。

import (
	"fmt"
	"image"
	"math"
	"syscall"
	"unsafe"
)

var (
	procLoadCursorW = user32.NewProc("LoadCursorW")
)

const (
	itemClassName   = "LunarHarnessDesktopPetItem"
	itemWindowTitle = "星月智能 · 投喂物品"
	wmSetCursor     = 0x0020
	idcHand         = 32649
	wmSetIcon       = 0x0080
)

var (
	itemClassAtom       uintptr
	itemWndProcCallback uintptr
)

// itemWindow 单件物品的窗口状态。
type itemWindow struct {
	hwnd     uintptr
	pet      *petWindow
	item     groundItem
	size     int
	x        int
	y        int
	dragging bool
	dragDX   int
	dragDY   int
}

func registerItemClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if itemClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(itemClassName)
	itemWndProcCallback = syscall.NewCallback(itemWndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcHand)
	cls := wndClassEx{
		lpfnWndProc:   itemWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册物品窗口类失败: %v", callErr)
	}
	itemClassAtom = atom
	return nil
}

// itemWindowSize 物品边长（随桌宠尺寸缩放）。
func (p *petWindow) itemWindowSize() int {
	factor := 0.44
	if p.brain != nil {
		factor = p.brain.cfg.itemSizeFactor
	}
	sizeValue := int(math.Round(float64(p.size) * factor))
	if sizeValue < 40 {
		sizeValue = 40
	}
	if sizeValue > 128 {
		sizeValue = 128
	}
	return sizeValue
}

// spawnItemWindow 为屏幕随机位置生成的地面物品创建窗口。
func (p *petWindow) spawnItemWindow(item groundItem) {
	if p.items == nil {
		p.items = make(map[int64]*itemWindow)
	}
	if _, exists := p.items[item.ID]; exists {
		return
	}
	if err := registerItemClass(); err != nil {
		return
	}
	sizeValue := p.itemWindowSize()
	x := int(math.Round(item.X)) - sizeValue/2
	y := int(math.Round(item.Y)) - sizeValue/2
	x, y = clampPetPosition(x, y, sizeValue)
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(itemClassName)
	title, _ := syscall.UTF16PtrFromString(itemWindowTitle)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExLayered|wsExTopmost|wsExToolWindow|wsExNoActivate),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		uintptr(x), uintptr(y), uintptr(sizeValue), uintptr(sizeValue),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return
	}
	win := &itemWindow{
		hwnd: hwnd,
		pet:  p,
		item: item,
		size: sizeValue,
		x:    x,
		y:    y,
	}
	p.items[item.ID] = win
	win.render()
	procShowWindow.Call(hwnd, swShowNoActivate)
}

// render 绘制留在原地的食物 / 饮品贴图（独立食物插画，不是人物帧）。
func (w *itemWindow) render() {
	img, err := loadPetAssetImage(w.item.Image, w.size)
	if err != nil {
		return
	}
	updateLayeredFromRGBA(w.hwnd, w.x, w.y, w.size, img)
}

// updateLayeredFromRGBA 把 RGBA 图像以预乘 BGRA 写入分层窗口。
func updateLayeredFromRGBA(hwnd uintptr, x, y, sizeValue int, img *image.RGBA) {
	screenDC, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	defer procDeleteDC.Call(memDC)

	bmi := bitmapInfo{}
	bmi.bmiHeader.biSize = uint32(unsafe.Sizeof(bmi.bmiHeader))
	bmi.bmiHeader.biWidth = int32(sizeValue)
	bmi.bmiHeader.biHeight = -int32(sizeValue)
	bmi.bmiHeader.biPlanes = 1
	bmi.bmiHeader.biBitCount = 32
	bmi.bmiHeader.biCompression = 0

	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), dibRGBColors,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 || bits == nil {
		return
	}
	oldBitmap, _, _ := procSelectObject.Call(memDC, hbmp)
	buf := unsafe.Slice((*byte)(bits), sizeValue*sizeValue*4)
	for i := range buf {
		buf[i] = 0
	}
	for yy := 0; yy < sizeValue; yy++ {
		srcRow := yy * img.Stride
		dstRow := yy * sizeValue * 4
		for xx := 0; xx < sizeValue; xx++ {
			si := srcRow + xx*4
			di := dstRow + xx*4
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
	dst := point{x: int32(x), y: int32(y)}
	sz := size{cx: int32(sizeValue), cy: int32(sizeValue)}
	src := point{x: 0, y: 0}
	blend := blendFunction{blendOp: acSrcOver, sourceConstantAlpha: 255, alphaFormat: acSrcAlpha}
	procUpdateLayeredWin.Call(hwnd, screenDC,
		uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&sz)),
		memDC, uintptr(unsafe.Pointer(&src)), 0,
		uintptr(unsafe.Pointer(&blend)), ulwAlpha)
	procSelectObject.Call(memDC, oldBitmap)
	procDeleteObject.Call(hbmp)
}

// removeItemWindow 销毁指定物品窗口并清理映射。
func (p *petWindow) removeItemWindow(id int64) {
	if p.items == nil {
		return
	}
	win, ok := p.items[id]
	if !ok {
		return
	}
	delete(p.items, id)
	if win.hwnd != 0 {
		procDestroyWindow.Call(win.hwnd)
		win.hwnd = 0
	}
}

// destroyAllItemWindows 关闭悬浮窗时清理全部物品窗口。
func (p *petWindow) destroyAllItemWindows() {
	if p.items == nil {
		return
	}
	for id, win := range p.items {
		if win.hwnd != 0 {
			procDestroyWindow.Call(win.hwnd)
		}
		delete(p.items, id)
	}
}

// itemByHwnd 按窗口句柄查找物品窗口。
func (p *petWindow) itemByHwnd(hwnd uintptr) *itemWindow {
	if p.items == nil {
		return nil
	}
	for _, win := range p.items {
		if win.hwnd == hwnd {
			return win
		}
	}
	return nil
}

// itemWndProc 物品窗口过程：支持拖拽与松手投喂判定。
func itemWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	win := pet.itemByHwnd(hwnd)
	if win == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmLButtonDown:
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		win.dragging = true
		win.dragDX = int(pt.x) - win.x
		win.dragDY = int(pt.y) - win.y
		procSetCapture.Call(hwnd)
		return 0
	case wmMouseMove:
		if !win.dragging {
			return 0
		}
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		nx := int(pt.x) - win.dragDX
		ny := int(pt.y) - win.dragDY
		win.x, win.y = nx, ny
		procSetWindowPos.Call(hwnd, ^uintptr(0), uintptr(nx), uintptr(ny),
			uintptr(win.size), uintptr(win.size), uintptr(0x0001|0x0010))
		// 同步物品中心位置到大脑，桌宠追踪时以最新位置为准。
		cx := float64(nx) + float64(win.size)/2
		cy := float64(ny) + float64(win.size)/2
		if pet.brain != nil {
			pet.brain.MoveGroundItem(cx, cy)
		}
		return 0
	case wmLButtonUp:
		if !win.dragging {
			return 0
		}
		win.dragging = false
		procReleaseCapture.Call()
		pet.onItemDropped(win)
		return 0
	case wmDestroy:
		if pet.items != nil {
			if current, ok := pet.items[win.item.ID]; ok && current == win {
				delete(pet.items, win.item.ID)
			}
		}
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// onItemDropped 松手时判定是否拖到了桌宠身上。
func (p *petWindow) onItemDropped(win *itemWindow) {
	if p.brain == nil || win == nil {
		return
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	itemCenterX := float64(win.x) + float64(win.size)/2
	itemCenterY := float64(win.y) + float64(win.size)/2
	pad := 12.0
	overPet := pointInRect(float64(pt.x), float64(pt.y), float64(p.x), float64(p.y), float64(p.size), pad) ||
		pointInRect(itemCenterX, itemCenterY, float64(p.x), float64(p.y), float64(p.size), pad)
	if !overPet {
		return
	}
	nowMS := nowMillis()
	if _, ok := p.brain.DeliverGroundItemByUser(nowMS); !ok {
		return
	}
	p.applyBrainEvents(nowMS, p.brain.TakeEvents())
	p.refreshStatusLabel()
	p.syncFrame(nowMS)
}

func pointInRect(x, y, rx, ry, sizeValue, pad float64) bool {
	return x >= rx-pad && x <= rx+sizeValue+pad && y >= ry-pad && y <= ry+sizeValue+pad
}
