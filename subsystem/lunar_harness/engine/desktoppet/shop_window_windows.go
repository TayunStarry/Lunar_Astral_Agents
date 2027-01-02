//go:build windows

package desktoppet

// shop_window_windows.go 小卖铺分层面板：商品购买、库存投喂、余额与最近 30 条购买记录。
//
// 交互：
//   - 桌面常驻悬浮小摊图标（stall_window_windows.go）：用户点击展开 / 收起面板，月华到达到访也会自动展开；
//     拖拽小摊或面板空白处可移动整间小卖铺位置；展开后 30 秒无操作自动折叠回小摊图标；
//   - 商品卡片「买1 / 买5」扣减星月币并入库存（单种上限 10 份，保质期 1 天）；
//   - 库存行「喂」先播放食物飞向月华的动画，抵达后结算饱食度与额外心情值；
//   - 面板显示星月币余额（上限 999）、库存数量与到期时间、最近 30 条购买记录。

import (
	"fmt"
	"image"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// ==== 颜色 ====

var (
	shopTextDark   = argbColor(255, 31, 35, 41)
	shopTextGrey   = argbColor(255, 118, 128, 144)
	shopTextMuted  = argbColor(255, 146, 156, 170)
	shopAccent     = argbColor(255, sendRed, sendGreen, sendBlue)
	shopAccentDark = argbColor(255, 0, 122, 210)
	shopAccentSoft = argbColor(255, 235, 246, 255)
	shopCardBg     = argbColor(255, 247, 249, 252)
	shopCardBorder = argbColor(255, 228, 234, 242)
	shopDisabledBg = argbColor(255, 227, 232, 239)
	shopDisabledFg = argbColor(255, 158, 168, 180)
	shopWhite      = argbColor(255, 255, 255, 255)
	shopGold       = argbColor(255, 255, 186, 40)
	shopDivider    = argbColor(255, 234, 239, 246)
)

// ==== 窗口类与开关 ====

func registerShopClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if shopClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(shopClassName)
	shopWndProcCallback = syscall.NewCallback(shopWndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	cls := wndClassEx{
		lpfnWndProc:   shopWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册小卖铺窗口类失败: %v", callErr)
	}
	shopClassAtom = atom
	return nil
}

func (p *petWindow) shopVisible() bool {
	if p.shopHwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(p.shopHwnd)
	return visible != 0
}

// toggleShop 点击悬浮小摊图标时开关小卖铺面板。
func (p *petWindow) toggleShop() {
	if p.shopVisible() {
		p.hideShopWindow()
		return
	}
	p.showShopWindow()
}

// touchShopActivity 记录面板最近一次有效操作时间，用于 30 秒无操作自动折叠。
func (p *petWindow) touchShopActivity(nowMS int64) {
	p.shopLastInteractMS = nowMS
}

// currentPanelPos 计算展开面板应放置的屏幕位置（始终吸附在当前小摊图标旁）。
func (p *petWindow) currentPanelPos() (int, int) {
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	return shopPanelPosForStall(p.stallX, p.stallY, screenW, screenH)
}

// showShopWindow 展开并激活小卖铺面板；仅用户点击悬浮小摊时调用，
// 月华自行购买 / 进食不打开界面。
func (p *petWindow) showShopWindow() {
	if err := registerShopClass(); err != nil {
		logger.Warn("DesktopPet", "打开小卖铺失败: %v", err)
		return
	}
	if p.shopVisible() {
		p.touchShopActivity(nowMillis())
		procSetForegroundWindow.Call(p.shopHwnd)
		procSetFocus.Call(p.shopHwnd)
		return
	}
	if p.shopHwnd == 0 {
		hInstance, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString(shopClassName)
		title, _ := syscall.UTF16PtrFromString(shopWindowTitle)
		hwnd, _, callErr := procCreateWindowExW.Call(
			uintptr(wsExTopmost|wsExToolWindow|wsExLayered),
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(title)),
			uintptr(wsPopup),
			0, 0, shopPanelWidth, shopPanelHeight, 0, 0, hInstance, 0,
		)
		if hwnd == 0 {
			logger.Warn("DesktopPet", "创建小卖铺窗口失败: %v", callErr)
			return
		}
		p.shopHwnd = hwnd
	}
	p.shopW = shopPanelWidth
	p.shopH = shopPanelHeight
	p.shopDragging = false
	p.shopPressed = false
	p.shopPressedAction = ""
	p.shopPressedKind = ""
	p.shopToast = ""
	p.shopToastUntilMS = 0
	p.shopX, p.shopY = p.currentPanelPos()
	p.touchShopActivity(nowMillis())
	p.renderShop()
	procShowWindow.Call(p.shopHwnd, swShow)
	procSetForegroundWindow.Call(p.shopHwnd)
	procSetFocus.Call(p.shopHwnd)
	p.renderStall()
	p.syncShopWindow(nowMillis())
}

// clampShopPosition 把面板位置约束在屏幕内（保留作面板边界约束与兼容测试）。
func clampShopPosition(x, y int) (int, int) {
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	maxX := screenW - shopPanelWidth
	maxY := screenH - shopPanelHeight
	if maxX < 0 {
		maxX = 0
	}
	if maxY < 0 {
		maxY = 0
	}
	if x < 0 {
		x = 0
	}
	if x > maxX {
		x = maxX
	}
	if y < 0 {
		y = 0
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

func (p *petWindow) hideShopWindow() {
	hadCapture := p.shopDragging || p.shopPressed
	p.shopDragging = false
	p.shopPressed = false
	p.shopPressedAction = ""
	p.shopPressedKind = ""
	p.shopLastInteractMS = 0
	if hadCapture {
		procReleaseCapture.Call()
	}
	if p.shopHwnd != 0 {
		procShowWindow.Call(p.shopHwnd, swHide)
	}
	if p.stallReady {
		petstate.SetShopPos(p.stallX, p.stallY)
	}
	p.renderStall()
}

// repositionShopWindows 小摊被拖拽时同步移动小摊图标与已展开的面板（面板保持吸附在小摊旁）。
func (p *petWindow) repositionShopWindows() {
	if p.stallHwnd != 0 {
		procSetWindowPos.Call(p.stallHwnd, 0, uintptr(p.stallX), uintptr(p.stallY), 0, 0,
			uintptr(0x0001|0x0004|0x0010)) // NOSIZE | NOZORDER | NOACTIVATE
	}
	if p.shopVisible() {
		p.shopX, p.shopY = p.currentPanelPos()
		procSetWindowPos.Call(p.shopHwnd, 0, uintptr(p.shopX), uintptr(p.shopY), 0, 0,
			uintptr(0x0001|0x0004|0x0010)) // NOSIZE | NOZORDER | NOACTIVATE
	}
}

// destroyShopWindows 销毁小卖铺面板、悬浮小摊与投喂飞行窗口。
func (p *petWindow) destroyShopWindows() {
	p.shopDragging = false
	p.shopPressed = false
	p.shopPressedAction = ""
	p.shopPressedKind = ""
	p.shopLastInteractMS = 0
	shopHwnd := p.shopHwnd
	p.shopHwnd = 0
	if shopHwnd != 0 {
		procDestroyWindow.Call(shopHwnd)
	}
	stallHwnd := p.stallHwnd
	p.stallHwnd = 0
	p.stallReady = false
	if stallHwnd != 0 {
		procDestroyWindow.Call(stallHwnd)
	}
	p.destroyFlyWindow()
}

// syncShopWindow 面板可见时按状态版本 / toast 过期按需重绘，并在 30 秒无操作后自动折叠。
func (p *petWindow) syncShopWindow(nowMS int64) {
	if !p.shopVisible() {
		return
	}
	interacting := p.shopDragging || p.shopPressed
	if interacting {
		p.touchShopActivity(nowMS)
	}
	if shopShouldAutoCollapse(nowMS, p.shopLastInteractMS, true, interacting) {
		p.hideShopWindow()
		return
	}
	toastExpired := p.shopToast != "" && p.shopToastUntilMS > 0 && nowMS >= p.shopToastUntilMS
	if toastExpired {
		p.shopToast = ""
		p.shopToastUntilMS = 0
	}
	if toastExpired || petstate.Version() != p.shopVersion {
		p.renderShop()
	}
}

// ==== 窗口过程 ====

func shopWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.shopHwnd != hwnd {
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
		pet.touchShopActivity(nowMillis())
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if hit, ok := shopHitTest(shopFoodKinds(), lx, ly); ok {
			if hit.action == shopActionFeed && pet.feedFlight == nil &&
				petstate.Snapshot(time.Now()).InventoryCount(hit.kind) <= 0 {
				pet.setShopToast("库存里没有这种食物")
				pet.renderShop()
				return 0
			}
			pet.shopPressed = true
			pet.shopPressedAction = hit.action
			pet.shopPressedKind = hit.kind
			pet.shopDragging = false
			procSetCapture.Call(hwnd)
			pet.renderShop()
			return 0
		}
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		pet.shopDragging = true
		pet.shopPressed = false
		pet.shopPressedAction = ""
		pet.shopPressedKind = ""
		// 拖动面板空白处 = 拖动整间小卖铺（小摊图标与面板一起移动）。
		pet.shopDragDX = int(pt.x) - pet.stallX
		pet.shopDragDY = int(pt.y) - pet.stallY
		procSetCapture.Call(hwnd)
		return 0
	case wmMouseMove:
		pet.touchShopActivity(nowMillis())
		if pet.shopDragging {
			var pt point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			nx, ny := clampStallPosition(int(pt.x)-pet.shopDragDX, int(pt.y)-pet.shopDragDY)
			if nx != pet.stallX || ny != pet.stallY {
				pet.stallX, pet.stallY = nx, ny
				pet.repositionShopWindows()
			}
			return 0
		}
		return 0
	case wmLButtonUp:
		pet.touchShopActivity(nowMillis())
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if pet.shopDragging {
			pet.shopDragging = false
			procReleaseCapture.Call()
			petstate.SetShopPos(pet.stallX, pet.stallY)
			pet.renderShop()
			return 0
		}
		if pet.shopPressed {
			action, kind := pet.shopPressedAction, pet.shopPressedKind
			pet.shopPressed = false
			pet.shopPressedAction = ""
			pet.shopPressedKind = ""
			procReleaseCapture.Call()
			if hit, ok := shopHitTest(shopFoodKinds(), lx, ly); ok && hit.action == action && hit.kind == kind {
				pet.performShopAction(action, kind)
				return 0
			}
			pet.renderShop()
			return 0
		}
		return 0
	case wmMouseWheel:
		pet.touchShopActivity(nowMillis())
		return 0
	case wmKeyDown:
		pet.touchShopActivity(nowMillis())
		if wParam == vkEscape {
			pet.hideShopWindow()
			return 0
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmCaptureChanged:
		if pet.shopDragging || pet.shopPressed {
			pet.shopDragging = false
			pet.shopPressed = false
			pet.shopPressedAction = ""
			pet.shopPressedKind = ""
			pet.renderShop()
		}
		return 0
	case wmDestroy:
		if pet.shopHwnd == hwnd {
			pet.shopHwnd = 0
		}
		pet.shopDragging = false
		pet.shopPressed = false
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ==== 业务操作 ====

func shopBuyerName() string {
	name := strings.TrimSpace(userDisplayName())
	if name == "" {
		return "玩家"
	}
	return name
}

func shopErrorMessage(err error) string {
	switch err {
	case petstate.ErrInsufficientCoins:
		return "星月币不足"
	case petstate.ErrStockFull:
		return fmt.Sprintf("该食物库存已达上限（单种最多 %d 份）", petstate.InventoryMaxPerKind)
	case petstate.ErrNoStock:
		return "库存里没有这种食物"
	case petstate.ErrUnknownFood:
		return "未知食物"
	case petstate.ErrInvalidQuantity:
		return "购买数量无效"
	default:
		return "操作失败"
	}
}

func (p *petWindow) setShopToast(text string) {
	p.shopToast = text
	p.shopToastUntilMS = time.Now().UnixMilli() + shopToastMS
}

// performShopAction 执行购买 / 投喂：扣减星月币入库存；投喂先放飞食物，飞抵月华后再结算属性。
func (p *petWindow) performShopAction(action, kind string) {
	now := time.Now()
	p.touchShopActivity(now.UnixMilli())
	switch action {
	case shopActionBuy1, shopActionBuy5:
		qty := shopActionQty(action)
		out, err := petstate.Buy(now, shopBuyerName(), kind, qty)
		if err != nil {
			p.setShopToast(shopErrorMessage(err))
			p.renderShop()
			return
		}
		p.setShopToast(fmt.Sprintf("已购买 %s ×%d，花费 %d 星月币", out.Food.Label, out.Count, out.TotalPrice))
		p.renderShop()
	case shopActionFeed:
		p.startFeedFlight(kind, now)
	}
}

// shopFeedSummary 把一次进食结果转成简短说明文字。
func shopFeedSummary(out petstate.FeedOutcome) string {
	parts := []string{fmt.Sprintf("饱食+%d", out.SatietyAfter-out.SatietyBefore)}
	if out.MoodDelta > 0 {
		parts = append(parts, fmt.Sprintf("心情+%d", out.MoodDelta))
	} else if out.MoodDelta < 0 {
		parts = append(parts, fmt.Sprintf("心情%d", out.MoodDelta))
	}
	if out.Overstuffed {
		parts = append(parts, "吃撑了")
	}
	return strings.Join(parts, " · ")
}

// showFeedFeedback 在桌宠本体上展示进食反馈（动画帧 + 标签 + 星屑动效）。
func (p *petWindow) showFeedFeedback(now time.Time, out petstate.FeedOutcome) {
	p.showCustomFeedFeedback(now, out, fmt.Sprintf("%s · %s", out.Food.Label, shopFeedSummary(out)))
}

func (p *petWindow) showCustomFeedFeedback(now time.Time, out petstate.FeedOutcome, label string) {
	nowMS := now.UnixMilli()
	if p.display != nil {
		p.display.Set(displayLayer{
			Kind:     displayLayerFeedback,
			Priority: displayPriorityFeedback,
			Frame:    out.Food.Frame,
			Label:    label,
			UntilMS:  nowMS + actionOneShotMS,
		})
	}
	p.triggerEffect(petEffectReminder)
	p.refreshStatusLabel()
	if out.Food.Frame != "" {
		p.setFrame(out.Food.Frame)
	}
}

// ==== 渲染 ====

// renderShop 重绘小卖铺面板并提交到分层窗口。
func (p *petWindow) renderShop() {
	if p.shopHwnd == 0 {
		return
	}
	now := time.Now()
	snap := petstate.Snapshot(now)
	pixels := renderShopPixels(p, now, snap)
	if pixels == nil {
		return
	}
	p.shopVersion = snap.Version
	updateLayeredARGB(p.shopHwnd, p.shopX, p.shopY, shopPanelWidth, shopPanelHeight, pixels)
}

func shopFoodGlyph(label string) string {
	runes := []rune(label)
	if len(runes) == 0 {
		return "?"
	}
	return string(runes[0])
}

func shopFoodPalette(kind string) (uint32, uint32) {
	switch kind {
	case "cake":
		return argbColor(255, 255, 232, 238), argbColor(255, 208, 86, 120)
	case "burger":
		return argbColor(255, 255, 240, 218), argbColor(255, 186, 114, 36)
	case "watermelon":
		return argbColor(255, 228, 246, 233), argbColor(255, 44, 148, 92)
	case "noodles":
		return argbColor(255, 255, 241, 224), argbColor(255, 176, 104, 44)
	case "drink":
		return argbColor(255, 228, 242, 255), argbColor(255, 42, 128, 200)
	case "fruit_tea":
		return argbColor(255, 238, 247, 222), argbColor(255, 110, 148, 52)
	default:
		return argbColor(255, 236, 240, 246), argbColor(255, 100, 112, 130)
	}
}

// fitShopText 把文本裁剪到 maxW 内（超出时以省略号结尾）。
func fitShopText(canvas *gdiCanvas, family uintptr, bold bool, size float64, text string, maxW float64) string {
	if family == 0 || text == "" {
		return text
	}
	w, _ := canvas.measureText(family, bold, size, text)
	if w <= maxW {
		return text
	}
	runes := []rune(text)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		candidate := string(runes) + "…"
		w, _ = canvas.measureText(family, bold, size, candidate)
		if w <= maxW {
			return candidate
		}
	}
	return "…"
}

func shopRecordTime(atMS int64, now time.Time) string {
	t := time.UnixMilli(atMS).In(now.Location())
	return t.Format("01-02 15:04")
}

func shopExpiryText(expiresAtMS int64, now time.Time) string {
	if expiresAtMS <= 0 {
		return ""
	}
	t := time.UnixMilli(expiresAtMS).In(now.Location())
	if t.Format("2006-01-02") == now.Format("2006-01-02") {
		return "至 " + t.Format("15:04")
	}
	return "至 " + t.Format("01-02 15:04")
}

func shopInventoryExpiry(snap petstate.Status, kind string) int64 {
	for _, item := range snap.Inventory {
		if item.Kind == kind {
			return item.ExpiresAt
		}
	}
	return 0
}

func shopRecordLabel(rec petstate.PurchaseRecord) string {
	if strings.TrimSpace(rec.Label) != "" {
		return rec.Label
	}
	if food, ok := petstate.FoodByKind(rec.Kind); ok {
		return food.Label
	}
	return rec.Kind
}

func shopRecordBuyer(buyer string) string {
	buyer = strings.TrimSpace(buyer)
	if buyer == "" {
		return "玩家"
	}
	return buyer
}

// renderShopPixels 绘制完整小卖铺面板（返回预乘 BGRA）。
func renderShopPixels(p *petWindow, now time.Time, snap petstate.Status) []byte {
	canvas, err := newGdiCanvas(shopPanelWidth, shopPanelHeight)
	if err != nil {
		return nil
	}
	family := sharedFontFamily(statusFontCandidates...)
	catalog := petstate.Catalog()
	cardIcons := make(map[string]*image.NRGBA, len(catalog))
	rowIcons := make(map[string]*image.NRGBA, len(catalog))
	for _, food := range catalog {
		cardIcons[food.Kind] = loadFoodIcon(food.Kind, 44)
		rowIcons[food.Kind] = loadFoodIcon(food.Kind, 28)
	}
	w := float64(shopPanelWidth)
	h := float64(shopPanelHeight)
	canvas.fillRoundRect(2, 4, w-4, h-6, 22, argbColor(34, 20, 28, 40))
	canvas.fillRoundRect(1, 1, w-2, h-4, 22, argbColor(250, inputBgRed, inputBgGreen, inputBgBlue))
	canvas.strokeRoundRect(1, 1, w-2, h-4, 22, 1, argbColor(46, 31, 35, 41))

	// 顶部：标题 / 说明 / 余额胶囊
	canvas.drawText(family, true, 19, "小卖铺", shopTextDark, shopPad, 30, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5, "每日余额低于 99 自动补贴 30 星月币 · 上限 999", shopTextGrey,
		shopPad, 50, alignNear, alignCenter)
	pill := shopBalancePillRect()
	canvas.fillRoundRect(float64(pill.x), float64(pill.y), float64(pill.w), float64(pill.h), 17, shopAccentSoft)
	canvas.strokeRoundRect(float64(pill.x), float64(pill.y), float64(pill.w), float64(pill.h), 17, 1, argbColor(110, 0, 153, 255))
	coinX := float64(pill.x) + 20
	coinY := float64(pill.y) + 17
	canvas.fillCircle(coinX, coinY, 8, shopGold)
	canvas.drawText(family, true, 9.5, "币", shopWhite, coinX, coinY-0.5, alignCenter, alignCenter)
	balance := fmt.Sprintf("星月币 %d / %d", snap.Coins, petstate.CoinsMax)
	canvas.drawText(family, true, 13, balance, shopAccentDark, float64(pill.x)+36, coinY, alignNear, alignCenter)
	canvas.line(shopPad, shopHeaderLineY, w-shopPad, shopHeaderLineY, 1, shopDivider)

	// 左列：商品
	canvas.drawText(family, true, 13, "商品", shopTextDark, shopLeftX, shopSectionY, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5,
		fmt.Sprintf("单种库存上限 %d 份 · 保质期 1 天", petstate.InventoryMaxPerKind),
		shopTextGrey, float64(shopLeftX+shopLeftW), shopSectionY, alignFar, alignCenter)

	pressedBuy := func(kind string) bool {
		return p.shopPressed && p.shopPressedKind == kind &&
			(p.shopPressedAction == shopActionBuy1 || p.shopPressedAction == shopActionBuy5)
	}
	pressedFeed := func(kind string) bool {
		return p.shopPressed && p.shopPressedKind == kind && p.shopPressedAction == shopActionFeed
	}

	for index, food := range catalog {
		card := shopFoodCardRect(index)
		x, y := float64(card.x), float64(card.y)
		cw, ch := float64(card.w), float64(card.h)
		bg, border := shopCardBg, shopCardBorder
		if pressedBuy(food.Kind) {
			bg = shopAccentSoft
			border = argbColor(160, 0, 153, 255)
		}
		canvas.fillRoundRect(x, y, cw, ch, 13, bg)
		canvas.strokeRoundRect(x, y, cw, ch, 13, 1, border)

		tileBg, tileFg := shopFoodPalette(food.Kind)
		canvas.fillRoundRect(x+8, y+8, 48, 48, 12, tileBg)
		if cardIcons[food.Kind] == nil {
			canvas.drawText(family, true, 20, shopFoodGlyph(food.Label), tileFg, x+32, y+31.5, alignCenter, alignCenter)
		}
		canvas.drawText(family, true, 14, food.Label, shopTextDark, x+62, y+20, alignNear, alignCenter)
		stats := fmt.Sprintf("饱食+%d  心情+%d", food.Satiety, food.Mood)
		canvas.drawText(family, false, 10, stats, shopTextGrey, x+62, y+34, alignNear, alignCenter)
		stock := snap.InventoryCount(food.Kind)
		canvas.drawText(family, false, 9, fmt.Sprintf("库存 %d/%d", stock, petstate.InventoryMaxPerKind),
			shopTextMuted, x+62, y+47, alignNear, alignCenter)
		canvas.drawText(family, true, 13, fmt.Sprintf("%d 币", food.Price), shopAccentDark,
			x+12, y+72, alignNear, alignCenter)

		for _, spec := range []struct {
			qty    int
			action string
			label  string
		}{
			{1, shopActionBuy1, "买1"},
			{5, shopActionBuy5, "买5"},
		} {
			btn := shopBuyButtonRect(card, spec.qty)
			enabled := snap.Coins >= food.Price*spec.qty && stock+spec.qty <= petstate.InventoryMaxPerKind
			color := shopAccent
			if !enabled {
				color = shopDisabledBg
			} else if p.shopPressed && p.shopPressedKind == food.Kind && p.shopPressedAction == spec.action {
				color = shopAccentDark
			}
			canvas.fillRoundRect(float64(btn.x), float64(btn.y), float64(btn.w), float64(btn.h), 8, color)
			textColor := shopWhite
			if !enabled {
				textColor = shopDisabledFg
			}
			canvas.drawText(family, true, 11, spec.label, textColor,
				float64(btn.x)+float64(btn.w)/2, float64(btn.y)+float64(btn.h)/2-0.5, alignCenter, alignCenter)
		}
	}

	// 左列：我的食物（库存数量与到期时间）
	canvas.drawText(family, true, 13, "我的食物", shopTextDark, shopLeftX, shopInvTitleY, alignNear, alignCenter)
	canvas.drawText(family, false, 9.5,
		fmt.Sprintf("共 %d 份 · 点击「喂」投喂月华", snap.TotalInventory()),
		shopTextGrey, float64(shopLeftX+shopLeftW), shopInvTitleY, alignFar, alignCenter)

	for index, food := range catalog {
		row := shopInvRowRect(index)
		x, y := float64(row.x), float64(row.y)
		rw, rh := float64(row.w), float64(row.h)
		count := snap.InventoryCount(food.Kind)
		bg, border := argbColor(255, 249, 251, 254), argbColor(255, 232, 238, 246)
		if pressedFeed(food.Kind) && count > 0 {
			bg = shopAccentSoft
			border = argbColor(160, 0, 153, 255)
		}
		canvas.fillRoundRect(x, y, rw, rh, 10, bg)
		canvas.strokeRoundRect(x, y, rw, rh, 10, 1, border)

		tileBg, tileFg := shopFoodPalette(food.Kind)
		canvas.fillRoundRect(x+4, y+3, 32, 28, 8, tileBg)
		if rowIcons[food.Kind] == nil {
			canvas.drawText(family, true, 11, shopFoodGlyph(food.Label), tileFg, x+20, y+16.5, alignCenter, alignCenter)
		}

		text := fmt.Sprintf("%s · 未购买", food.Label)
		textColor := shopTextGrey
		if count > 0 {
			text = fmt.Sprintf("%s ×%d", food.Label, count)
			textColor = shopTextDark
		}
		canvas.drawText(family, count > 0, 11, text, textColor, x+40, y+rh/2, alignNear, alignCenter)
		if count > 0 {
			expiry := shopExpiryText(shopInventoryExpiry(snap, food.Kind), now)
			if expiry != "" {
				canvas.drawText(family, false, 9, expiry, shopTextMuted,
					x+rw-8-shopFeedBtnW-8, y+rh/2, alignFar, alignCenter)
			}
		}

		btn := shopFeedButtonRect(row)
		enabled := count > 0
		color := shopAccent
		if !enabled {
			color = shopDisabledBg
		} else if pressedFeed(food.Kind) {
			color = shopAccentDark
		}
		canvas.fillRoundRect(float64(btn.x), float64(btn.y), float64(btn.w), float64(btn.h), 8, color)
		textColor = shopWhite
		if !enabled {
			textColor = shopDisabledFg
		}
		canvas.drawText(family, true, 11, "喂", textColor,
			float64(btn.x)+float64(btn.w)/2, float64(btn.y)+float64(btn.h)/2-0.5, alignCenter, alignCenter)
	}

	// 右列：最近 30 条购买记录
	rx, ry := float64(shopRecordsX), float64(shopRecordsY)
	rw, rh := float64(shopRecordsW), float64(shopRecordsH)
	canvas.fillRoundRect(rx, ry, rw, rh, 14, shopCardBg)
	canvas.strokeRoundRect(rx, ry, rw, rh, 14, 1, shopCardBorder)
	canvas.drawText(family, true, 12, "最近购买记录", shopTextDark, rx+12, ry+22, alignNear, alignCenter)
	canvas.drawText(family, false, 9, fmt.Sprintf("最多 %d 条", petstate.PurchaseRecordLimit),
		shopTextMuted, rx+rw-12, ry+22, alignFar, alignCenter)
	canvas.line(rx+12, shopDividerY, rx+rw-12, shopDividerY, 1, shopDivider)
	if len(snap.Records) == 0 {
		canvas.drawText(family, false, 10.5, "还没有购买记录", shopTextMuted,
			rx+rw/2, ry+rh/2, alignCenter, alignCenter)
	} else {
		for i, rec := range snap.Records {
			if i >= shopRecordRows {
				break
			}
			lineY := float64(shopRecordTopY + i*shopRecordLineH)
			canvas.drawText(family, false, 9.5, shopRecordTime(rec.At, now), shopTextMuted,
				rx+12, lineY, alignNear, alignCenter)
			body := fmt.Sprintf("%s  %s×%d", shopRecordBuyer(rec.Buyer), shopRecordLabel(rec), rec.Count)
			body = fitShopText(canvas, family, false, 10.5, body, float64(shopRecordsW-12-72-8))
			canvas.drawText(family, false, 10.5, body, shopTextDark, rx+84, lineY, alignNear, alignCenter)
		}
	}

	// 底部：操作反馈 toast 或月华当前状态
	footerY := float64(shopFooterY)
	toastActive := p.shopToast != "" && (p.shopToastUntilMS == 0 || now.UnixMilli() < p.shopToastUntilMS)
	if toastActive {
		toast := fitShopText(canvas, family, true, 10.5, p.shopToast, float64(shopLeftW))
		canvas.drawText(family, true, 10.5, toast, shopAccentDark, shopLeftX, footerY, alignNear, alignCenter)
	} else {
		status := fmt.Sprintf("月华  饱食 %d/%d · 心情 %d/%d",
			snap.SatietyOf(petstate.PersonaLunar), petstate.SatietyMax,
			snap.MoodOf(petstate.PersonaLunar), petstate.MoodMax)
		canvas.drawText(family, false, 10.5, status, shopTextGrey, shopLeftX, footerY, alignNear, alignCenter)
		canvas.drawText(family, false, 9, "拖动可移动小摊 · 30 秒无操作自动折叠", shopTextMuted,
			float64(shopLeftX+shopLeftW), footerY, alignFar, alignCenter)
	}

	pixels := canvas.finish()
	for index, food := range catalog {
		if icon := cardIcons[food.Kind]; icon != nil {
			r := shopFoodCardIconRect(shopFoodCardRect(index))
			compositeNRGBAOverBGRA(pixels, shopPanelWidth, shopPanelHeight, icon, r.x, r.y)
		}
		if icon := rowIcons[food.Kind]; icon != nil {
			r := shopFoodInvIconRect(shopInvRowRect(index))
			compositeNRGBAOverBGRA(pixels, shopPanelWidth, shopPanelHeight, icon, r.x, r.y)
		}
	}
	return premultiplyBGRA(pixels)
}
