//go:build windows

package desktoppet

// window_lifecycle_windows.go 桌宠窗口生命周期、状态切换与窗口类注册。

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// ==== 生命周期 ====

// Open 打开桌面悬浮精灵；已打开时只把现有窗口置前。
func Open(opts Options) error {
	petMu.Lock()
	if activePet != nil {
		pet := activePet
		petMu.Unlock()
		pet.bringToFront()
		return nil
	}
	petMu.Unlock()

	sizeValue := opts.Size
	if sizeValue <= 0 {
		sizeValue = loadSavedPetSize()
	}
	if sizeValue <= 0 {
		sizeValue = defaultPetSize
	}
	sizeValue = clampPetSize(sizeValue)

	created := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		pet, err := createPetWindow(sizeValue, opts.OnOpenChat)
		if err != nil {
			created <- err
			return
		}
		petMu.Lock()
		activePet = pet
		petMu.Unlock()
		created <- nil

		pet.messageLoop()

		petMu.Lock()
		if activePet == pet {
			activePet = nil
		}
		petMu.Unlock()
		pet.release()
	}()
	return <-created
}

// IsOpen 悬浮精灵是否已打开。
func IsOpen() bool {
	petMu.Lock()
	defer petMu.Unlock()
	return activePet != nil
}

// Close 关闭悬浮精灵（跨线程投递 WM_CLOSE，由窗口线程销毁）。
func Close() {
	if pet := lookupPet(); pet != nil {
		procPostMessageW.Call(pet.hwnd, wmClose, 0, 0)
	}
}

func lookupPet() *petWindow {
	petMu.Lock()
	defer petMu.Unlock()
	return activePet
}

func (p *petWindow) bringToFront() {
	procSetWindowPos.Call(p.hwnd, ^uintptr(0), uintptr(p.x), uintptr(p.y), uintptr(p.size), uintptr(p.size),
		uintptr(0x0001|0x0010)) // NOSIZE | NOACTIVATE
}

// shutdown 销毁宠物窗口时的统一清理：
// 无论从设置面板关闭桌宠、Close() 还是系统销毁进入，都必须带走输入条 / 状态文字 / 设置面板 / 小卖铺 / 语音 / 状态长连接。
func (p *petWindow) shutdown() {
	petMu.Lock()
	if activePet == p {
		activePet = nil
	}
	petMu.Unlock()
	stopVoiceForPet(p)
	p.stopAgentChannel()
	p.stopPetTTSPlayer()
	// 输入条 / 状态胶囊 / 设置面板 / 键帽叠加层 / 小卖铺（面板 + 悬浮小摊 + 投喂飞行）窗口清理
	uninstallKeyboardHook()
	p.clearKeycapOverlay()
	if p.stallReady {
		petstate.SetShopPos(p.stallX, p.stallY)
	}
	p.destroyShopWindows()
	if p.statusHwnd != 0 {
		procDestroyWindow.Call(p.statusHwnd)
		p.statusHwnd = 0
		p.statusLabel = 0
	}
	if p.inputHwnd != 0 {
		procDestroyWindow.Call(p.inputHwnd)
		p.inputHwnd = 0
		p.inputEdit = 0
	}
	if p.inputBgHwnd != 0 {
		procDestroyWindow.Call(p.inputBgHwnd)
		p.inputBgHwnd = 0
	}
	if p.settingsHwnd != 0 {
		p.destroySettingsPanel()
	}
	if p.effects != nil {
		p.effects.reset()
	}
	savePetSize(p.size)
	p.release()
}

// postState 后台协程把状态同步到窗口线程。
func (p *petWindow) postState(state int) {
	if p.hwnd != 0 {
		procPostMessageW.Call(p.hwnd, wmPetState, uintptr(state), 0)
	}
}

// captureScreen 截屏：先隐藏悬浮精灵与输入条，截完再恢复（避免把自己截进去）。
func (p *petWindow) captureScreen() {
	p.CancelBehaviorForInterrupt()
	p.inputWasVisible = p.inputVisible()
	procShowWindow.Call(p.hwnd, swHide)
	if p.inputHwnd != 0 {
		procShowWindow.Call(p.inputHwnd, swHide)
	}
	if p.inputBgHwnd != 0 {
		procShowWindow.Call(p.inputBgHwnd, swHide)
	}
	go func() {
		time.Sleep(captureHideDelayMS * time.Millisecond)
		_ = captureAndSendScreenshot()
		p.postState(petStateRestore)
		p.postState(petStateScreenshot)
	}()
}

// applyState 在窗口线程应用语音 / 截图等临时展示状态（写入展示层，由大脑统一驱动状态展示）。
func (p *petWindow) applyState(state int) {
	nowMS := nowMillis()
	switch state {
	case petStateWaiting:
		p.display.Set(displayLayer{
			Kind:     displayLayerVoice,
			Priority: displayPriorityVoice,
			Frame:    waitingFrame,
			Label:    "等待回应",
		})
	case petStateVoiceListening:
		p.display.Set(displayLayer{
			Kind:     displayLayerVoiceLabel,
			Priority: displayPriorityVoiceLabel,
			Label:    "聆听中",
		})
	case petStateVoiceCapturing:
		p.display.Set(displayLayer{
			Kind:     displayLayerVoiceLabel,
			Priority: displayPriorityVoiceLabel,
			Label:    "录音中",
		})
	case petStateVoiceIdle:
		p.display.Clear(displayLayerVoiceLabel)
	case petStateScreenshot:
		p.display.Set(displayLayer{
			Kind:     displayLayerScreenshot,
			Priority: displayPriorityScreenshot,
			Frame:    screenshotFrame,
			UntilMS:  nowMS + screenshotFeedbackMS,
		})
	case petStateRestore:
		procShowWindow.Call(p.hwnd, swShowNoActivate)
		if p.inputWasVisible {
			p.showInput()
		}
		p.inputWasVisible = false
		p.display.Clear(displayLayerVoice)
		p.display.Clear(displayLayerScreenshot)
	case petStateVoiceFailure:
		p.display.Clear(displayLayerVoiceLabel)
		p.display.Clear(displayLayerVoice)
	case petStateIdle:
		p.display.Clear(displayLayerVoice)
	default:
		p.display.Clear(displayLayerVoice)
	}
	p.refreshStatusLabel()
}

// ==== 创建窗口 ====

func createPetWindow(sizeValue int, onOpenChat func()) (*petWindow, error) {
	if err := registerPetClass(); err != nil {
		return nil, err
	}
	hInstance, _, _ := procGetModuleHandle_Call()
	className, _ := syscall.UTF16PtrFromString(petClassName)
	title, _ := syscall.UTF16PtrFromString(petWindowTitle)

	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	x := (screenW - sizeValue) / 2
	y := screenH - sizeValue - 120
	x, y = clampPetPosition(x, y, sizeValue)

	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(wsExLayered|wsExTopmost|wsExToolWindow|wsExNoActivate),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		uintptr(x), uintptr(y), uintptr(sizeValue), uintptr(sizeValue),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("创建悬浮精灵窗口失败: %v", callErr)
	}

	cfg := defaultPetConfig()
	cfg.seed = time.Now().UnixNano()
	now := time.Now()
	// 启动即做一次自然日检测（余额低于 99 自动补贴、清理过期库存）。
	petstate.EnsureDaily(now)
	pet := &petWindow{
		hwnd:            hwnd,
		size:            sizeValue,
		x:               x,
		y:               y,
		onOpenChat:      onOpenChat,
		brain:           newPetBrain(cfg, newPetRNG(cfg.seed^0x2F6E2B1)),
		animator:        newIdleAnimator(cfg, newPetRNG(cfg.seed^0x517CC1B7)),
		display:         newDisplayController(),
		clicks:          newClickTracker(cfg, newPetRNG(cfg.seed^0x6C078965)),
		reminders:       newReminderScheduler(cfg),
		effects:         newPetEffectSystem(),
		tickIntervalMS:  tickIntervalMS,
		stateLastTickMS: now.UnixMilli(),
	}
	pet.keycapDisplay = newKeycapDisplay()
	pet.initSurface()
	procSetTimer.Call(hwnd, 1, uintptr(tickIntervalMS), 0)
	procShowWindow.Call(hwnd, swShowNoActivate)
	pet.setFrame(idleViews[0].frame)
	pet.ensureStatusWindow()
	if err := pet.ensureStallWindow(); err != nil {
		logger.Warn("DesktopPet", "创建悬浮小摊失败: %v", err)
	}
	go warmDesktopPetUI(sizeValue)
	pet.startAgentChannel()
	pet.startPetTTSPlayer()
	return pet, nil
}

// procGetModuleHandle_Call 读取当前进程模块句柄。
func procGetModuleHandle_Call() (uintptr, uintptr, error) {
	return procGetModuleHandleW.Call(0)
}

// registerPetClass 注册窗口类；显式指定标准箭头光标。
func registerPetClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if petClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(petClassName)
	petWndProcCallback = syscall.NewCallback(petWndProc)
	// 注册类时提供箭头光标，避免透明分层窗口在鼠标悬停时沿用系统忙碌/转圈光标。
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	cls := wndClassEx{
		style:         csDblClks,
		lpfnWndProc:   petWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册悬浮精灵窗口类失败: %v", callErr)
	}
	petClassAtom = atom
	return nil
}
