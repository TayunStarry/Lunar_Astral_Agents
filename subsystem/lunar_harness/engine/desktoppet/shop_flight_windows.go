//go:build windows

package desktoppet

// shop_flight_windows.go 投喂飞行窗口：点击「喂」后食物图标沿抛物线飞向月华，抵达时才结算进食与反馈。

import (
	"fmt"
	"math"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// registerFlyClass 注册投喂飞行分层窗口类。
func registerFlyClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if flyClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(shopFlyClassName)
	flyWndProcCallback = syscall.NewCallback(flyWndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	cls := wndClassEx{
		lpfnWndProc:   flyWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册投喂飞行窗口类失败: %v", callErr)
	}
	flyClassAtom = atom
	return nil
}

func flyWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if msg == wmDestroy && pet != nil && pet.flyHwnd == hwnd {
		pet.flyHwnd = 0
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (p *petWindow) ensureFlyWindow() {
	if p.flyHwnd != 0 {
		return
	}
	if err := registerFlyClass(); err != nil {
		logger.Warn("DesktopPet", "创建投喂飞行窗口失败: %v", err)
		return
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(shopFlyClassName)
	title, _ := syscall.UTF16PtrFromString("")
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExLayered|wsExTransparent|wsExNoActivate),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, shopFlyWindowSize, shopFlyWindowSize, 0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		logger.Warn("DesktopPet", "创建投喂飞行窗口失败: %v", callErr)
		return
	}
	p.flyHwnd = hwnd
}

func shopFoodIndex(kind string) int {
	for i, food := range petstate.Catalog() {
		if food.Kind == kind {
			return i
		}
	}
	return -1
}

// startFeedFlight 从当前点击的库存行「喂」按钮放飞食物；飞行途中不结算属性，抵达后再调用 FeedFromInventory。
func (p *petWindow) startFeedFlight(kind string, now time.Time) bool {
	if p.feedFlight != nil {
		p.setShopToast("月华正在吃上一份呢，稍等一下…")
		p.renderShop()
		return false
	}
	if petstate.Snapshot(now).InventoryCount(kind) <= 0 {
		p.setShopToast(shopErrorMessage(petstate.ErrNoStock))
		p.renderShop()
		return false
	}
	index := shopFoodIndex(kind)
	if index < 0 {
		p.setShopToast(shopErrorMessage(petstate.ErrUnknownFood))
		p.renderShop()
		return false
	}
	startX := float64(p.stallX + stallIconSize/2)
	startY := float64(p.stallY + stallIconSize/2)
	if p.shopVisible() {
		btn := shopFeedButtonRect(shopInvRowRect(index))
		startX = float64(p.shopX + btn.x + btn.w/2)
		startY = float64(p.shopY + btn.y + btn.h/2)
	}
	pixels := foodFlightPixels(kind)
	flight := &foodFlightState{
		kind:    kind,
		startMS: now.UnixMilli(),
		startX:  startX,
		startY:  startY,
		pixels:  pixels,
	}
	p.feedFlight = flight
	p.setShopToast("食物正飞向月华…")
	p.renderShop()
	p.ensureFlyWindow()
	if p.flyHwnd != 0 && len(pixels) > 0 {
		x, y := flightWindowPos(flight.startX, flight.startY)
		updateLayeredARGB(p.flyHwnd, x, y, shopFlyWindowSize, shopFlyWindowSize, pixels)
		procShowWindow.Call(p.flyHwnd, swShowNoActivate)
	}
	return true
}

func flightWindowPos(cx, cy float64) (int, int) {
	return int(math.Round(cx - float64(shopFlyWindowSize)/2)), int(math.Round(cy - float64(shopFlyWindowSize)/2))
}

// feedFlightTarget 月华当前身体中心（随桌宠位置 / 尺寸实时变化）。
func (p *petWindow) feedFlightTarget() petPoint {
	return petPoint{
		x: float64(p.x) + float64(p.size)/2,
		y: float64(p.y) + float64(p.size)*0.48,
	}
}

func (p *petWindow) moveFlyWindow(pos petPoint) {
	if p.flyHwnd == 0 {
		return
	}
	x, y := flightWindowPos(pos.x, pos.y)
	procSetWindowPos.Call(p.flyHwnd, ^uintptr(0), uintptr(x), uintptr(y), 0, 0,
		uintptr(0x0001|0x0010)) // NOSIZE | NOACTIVATE
}

func (p *petWindow) hideFlyWindow() {
	if p.flyHwnd != 0 {
		procShowWindow.Call(p.flyHwnd, swHide)
	}
}

// tickFeedFlight 推进投喂飞行；每拍移动飞行窗口，抵达月华后结算进食并播放进食反馈。
func (p *petWindow) tickFeedFlight(now time.Time, nowMS int64) {
	flight := p.feedFlight
	if flight == nil {
		return
	}
	progress := shopFeedFlightProgress(flight.startMS, nowMS)
	if progress < 1 {
		target := p.feedFlightTarget()
		start := petPoint{x: flight.startX, y: flight.startY}
		p.moveFlyWindow(shopFeedFlightPoint(start, target, progress))
		return
	}
	p.feedFlight = nil
	p.hideFlyWindow()

	out, err := petstate.FeedFromInventory(now, petstate.PersonaLunar, flight.kind, true)
	if err != nil {
		p.setShopToast(shopErrorMessage(err))
		p.renderShop()
		return
	}
	p.setShopToast(fmt.Sprintf("已投喂月华 %s（%s）", out.Food.Label, shopFeedSummary(out)))
	p.renderShop()
	p.showFeedFeedback(now, out)
	dispatchFeedPrompt(buildFeedAgentPrompt(userDisplayName(), out))
}

func (p *petWindow) destroyFlyWindow() {
	p.feedFlight = nil
	hwnd := p.flyHwnd
	p.flyHwnd = 0
	if hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}
