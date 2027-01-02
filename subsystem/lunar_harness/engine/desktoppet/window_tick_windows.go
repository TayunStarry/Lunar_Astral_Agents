//go:build windows

package desktoppet

// window_tick_windows.go 窗口节拍、统一状态推进、大脑事件应用、帧同步与动效触发。

import (
	"fmt"
	"math"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// ==== 节拍：统一状态 / 外观帧 / 行为事件 / 动效 / 提醒 ====

// onTick 动画节拍：推进行为大脑、统一状态、展示层、键帽、小卖铺与提醒判定，并同步外观帧。
func (p *petWindow) onTick() {
	now := time.Now()
	nowMS := now.UnixMilli()
	p.lastTick = now
	if p.brain == nil || p.display == nil {
		return
	}
	p.display.ClearExpired(nowMS)

	// 统一状态节拍：每日检测（余额补贴 + 过期库存清理）与饥饿心情流失。
	// dt 在休眠 / 卡顿恢复后钳制为单拍，避免一次性扣掉大量心情值。
	snap := petstate.Snapshot(now)
	stateDT := time.Duration(tickIntervalMS) * time.Millisecond
	if p.stateLastTickMS > 0 {
		if d := time.Duration(nowMS-p.stateLastTickMS) * time.Millisecond; d > 0 && d <= 5*time.Second {
			stateDT = d
		}
	}
	p.stateLastTickMS = nowMS
	petstate.Tick(now, p.brain.Mode().isFreeState(), stateDT)

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	area := currentWorkArea()
	interrupt := p.inputVisible() || p.settingsVisible() || voiceRunning()

	// 行走帧就绪表：方向切换时若目标方向尚未解码完成，大脑会先暂停移动等待。
	var walkReady [8]bool
	for i, dir := range walkDirections {
		walkReady[i] = dir.file != "" && cachedAnimatedAsset(dir.file, p.size) != nil
	}
	if p.brain.MovePaused() {
		pending := p.brain.PendingWalkDir()
		if pending >= 0 && pending < len(walkDirections) && walkDirections[pending].file != "" {
			requestAnimatedAsset(walkDirections[pending].file, p.size, true)
		}
	}
	shopPoint, shopValid := p.shopAnchor()

	input := petBrainInput{
		nowMS: nowMS,
		workArea: petWorkArea{
			left: float64(area.left), top: float64(area.top),
			right: float64(area.right), bottom: float64(area.bottom),
		},
		pet: petRect{
			x: float64(p.x), y: float64(p.y),
			w: float64(p.size), h: float64(p.size),
		},
		cursor:                petPoint{x: float64(pt.x), y: float64(pt.y)},
		cursorValid:           true,
		externalDisplayActive: p.display.Active(nowMS),
		dragging:              p.dragging && p.dragMoved,
		userInterrupt:         interrupt,

		satiety:      snap.SatietyOf(petstate.PersonaLunar),
		hasInventory: snap.TotalInventory() > 0,
		canBuyFood:   snap.Coins >= petstate.MinFoodPrice(),
		shop:         shopPoint,
		shopValid:    shopValid,
		walkReady:    walkReady,
	}
	events := p.brain.Tick(input)
	p.applyBrainEvents(nowMS, events)

	// 位置同步：移动中以及到达目标的那一拍都把窗口对齐到大脑位置（拖拽中由鼠标驱动）。
	if p.brain.Mode() != modeDragging && (p.brain.Mode().isMovingMode() || p.display.Active(nowMS)) {
		pos := p.brain.Position()
		nx := int(math.Round(pos.x))
		ny := int(math.Round(pos.y))
		if nx != p.x || ny != p.y {
			p.moveTo(nx, ny)
		}
	}
	p.tickFeedFlight(now, nowMS)

	// 粒子动效更新；活动期间每拍重绘
	effectsActive := false
	if p.effects != nil {
		effectsActive = p.effects.update(nowMS)
	}
	defer func() {
		if p.effects != nil && (effectsActive || p.effectsWereActive) {
			p.redrawCurrentFrame(nowMS)
		}
		p.effectsWereActive = effectsActive
		fast := p.brain.Mode().isMovingMode() || p.brain.MovePaused() || effectsActive || p.animBase != "" || p.feedFlight != nil
		p.ensureTickCadence(fast)
	}()

	p.tickReminder(now, nowMS)
	p.tickHungerBrokeNotice(now)
	p.syncStallWindow()
	p.syncShopWindow(nowMS)
	p.syncSettingsPanel(nowMS)
	p.refreshStatusLabel()
	p.syncFrame(nowMS)
}

// shopAnchor 返回月华到访小摊时的站位中心点（常驻小摊图标旁，不遮挡小摊）。
func (p *petWindow) shopAnchor() (petPoint, bool) {
	if !p.stallReady {
		return petPoint{}, false
	}
	area := currentWorkArea()
	return shopStandPoint(p.stallX, p.stallY, p.size, petWorkArea{
		left: float64(area.left), top: float64(area.top),
		right: float64(area.right), bottom: float64(area.bottom),
	}), true
}

// tickHungerBrokeNotice 月华又饿又没钱买吃的时，把真实处境告诉她，由月华开口回复用户。
// 条件：饱食度过低、星月币不足买最便宜的食物、小卖铺没有库存；不再按自然日限制一次，
// 同一次持续状态只通知一轮，等条件解除后再次陷入可再次触发。
func (p *petWindow) tickHungerBrokeNotice(now time.Time) {
	if p.brain == nil || p.display == nil {
		return
	}
	snap := petstate.Snapshot(now)
	if !hungerBrokeNoticeNeeded(snap) {
		p.hungerNotifier.Reset()
		return
	}
	if !p.brain.Mode().isFreeState() {
		return
	}
	if !p.hungerNotifier.TryClaim(now.UnixMilli()) {
		return
	}
	prompt := hungerNoMoneyPrompt(snap)
	go func() {
		if err := sendReminderMessage(prompt); err != nil {
			p.hungerNotifier.Release(time.Now().UnixMilli())
			logger.Warn("DesktopPet", "饥饿与星月币提醒发送失败: %v", err)
		}
	}()
}

// applyBrainEvents 把大脑事件映射到窗口层动作与统一状态数值变动。
func (p *petWindow) applyBrainEvents(nowMS int64, events []petBrainEvent) {
	now := time.UnixMilli(nowMS)
	for _, ev := range events {
		switch ev.Type {
		case eventModeChanged:
			// 键盘钩子只在待机状态下监听：进入待机安装，离开待机立即卸载。
			if ev.FromMode == modeIdle && ev.ToMode != modeIdle {
				uninstallKeyboardHook()
			}
			if ev.FromMode == modeIdle || ev.ToMode == modeIdle {
				if p.animator != nil {
					p.animator.Reset(nowMS)
				}
			}
			if ev.ToMode == modeIdle {
				if err := installKeyboardHook(p.hwnd, wmPetKey); err != nil {
					logger.Warn("DesktopPet", "安装待机按键监听钩子失败: %v", err)
				}
				if p.display != nil {
					p.display.Clear(displayLayerFeedback)
				}
				if p.brain != nil {
					p.setFrame(idleViews[p.brain.ViewIdx()].frame)
				}
			}
		case eventIdleViewChanged:
			// 仅待机态直接换帧；拖拽 / 按键展示 / 移动 / 展示层由各自逻辑控制外观，
			// 避免朝向采样在非待机状态覆盖当前动作帧。
			if p.brain != nil && p.brain.Mode() == modeIdle && ev.View >= 0 && ev.View < len(idleViews) {
				p.setFrame(idleViews[ev.View].frame)
			}
		case eventKeyEchoFinished:
			p.clearKeycapOverlay()
		case eventMoveStarted:
			// 每次执行移动动作（自由位移 / 去小卖铺）扣除固定饱食度。
			petstate.ApplyMoveCost(now, petstate.PersonaLunar)
			if ev.Frame != "" {
				p.setFrame(ev.Frame)
			}
		case eventMouseFollowStarted:
			petstate.ApplyMoveCost(now, petstate.PersonaLunar)
			if ev.Frame != "" {
				p.setFrame(ev.Frame)
			}
		case eventMoveDirChanged:
			p.handleMoveDirChanged(nowMS, ev)
		case eventShopArrived:
			p.handleShopArrived(now, nowMS, ev.ShopPurpose)
		case eventDragStarted:
			p.showFrame(nowMS, liftedFrame)
		case eventDragEnded:
			p.triggerEffect(petEffectDrop)
		case eventStateDisplayFinished:
			if p.display != nil {
				p.display.Clear(displayLayerFeedback)
			}
			p.refreshStatusLabel()
		}
	}
}

// handleMoveDirChanged 处理行走方向切换：未就绪时加速解码并保持暂停；
// 就绪后立即展示目标方向行走帧。
func (p *petWindow) handleMoveDirChanged(nowMS int64, ev petBrainEvent) {
	if ev.Dir < 0 || ev.Dir >= len(walkDirections) {
		return
	}
	file := walkDirections[ev.Dir].file
	if file == "" {
		return
	}
	requestAnimatedAsset(file, p.size, true)
	if ev.Pending {
		return
	}
	if p.brain != nil && p.brain.Mode().isMovingMode() {
		p.showWalkFrame(nowMS)
	}
}

// handleShopArrived 月华到达小卖铺：不打开小卖铺界面，直接就地购买 / 取用并吃掉；
// 库存有食物直接吃，没有则现场买一份吃掉，并在桌宠本体上给出进食反馈。
func (p *petWindow) handleShopArrived(now time.Time, nowMS int64, purpose string) {
	var (
		feed     petstate.FeedOutcome
		ok       bool
		ateStock bool
	)
	switch purpose {
	case shopPurposeEatStock:
		feed, ok = petstate.EatAnyFromInventory(now, petstate.PersonaLunar, false)
		ateStock = ok
		if !ok {
			// 库存恰好过期 / 已被投喂完：改用现场购买一份。
			if out, bought := petstate.SelfBuyAndEat(now); bought && out.Feed.Food.Kind != "" {
				feed, ok = out.Feed, true
			}
		}
	case shopPurposeSelfBuy:
		if out, bought := petstate.SelfBuyAndEat(now); bought && out.Feed.Food.Kind != "" {
			feed, ok = out.Feed, true
		} else if f, ate := petstate.EatAnyFromInventory(now, petstate.PersonaLunar, false); ate {
			feed, ok = f, true
			ateStock = true
		}
	}
	if !ok {
		return
	}
	prefix := "买了"
	if ateStock {
		prefix = "吃了"
	}
	label := fmt.Sprintf("%s%s · %s", prefix, feed.Food.Label, shopFeedSummary(feed))
	p.setShopToast("月华" + label)
	p.renderShop()
	p.showCustomFeedFeedback(now, feed, label)
}

// showFrame 展示基础帧；manifest.animations 为它配置了动画 WebP 时按资源内嵌帧时长推进当前帧。
func (p *petWindow) showFrame(nowMS int64, base string) {
	if base == "" {
		return
	}
	clip, ok := loadAgentManifest().Animations[base]
	if !ok || clip.File == "" {
		p.animBase = ""
		p.setFrame(base)
		return
	}
	clipData := requestAnimatedAsset(clip.File, p.size, true)
	if clipData == nil || len(clipData.frames) == 0 {
		// 后台尚未解码完成：保持当前帧，解码完成后由 wmPetAssetReady 重新同步。
		return
	}
	if p.animBase != base {
		p.animBase = base
		p.animSinceMS = nowMS
	}
	idx := clipFrameIndexAt(clipData, clip, nowMS-p.animSinceMS)
	if idx < 0 {
		return
	}
	p.setFrameImage(fmt.Sprintf("%s#%d", clip.File, idx), clipData.frames[idx])
}

// showWalkFrame 按当前行走方向播放对应的动画 WebP 帧。
// 目标方向帧尚未解码完成时保持上一帧（移动已被大脑暂停，等帧就绪后再继续）。
func (p *petWindow) showWalkFrame(nowMS int64) {
	dirIdx := p.brain.WalkDir()
	if dirIdx < 0 || dirIdx >= len(walkDirections) {
		dirIdx = 0
	}
	dir := walkDirections[dirIdx]
	if dir.file == "" {
		return
	}
	clipData := requestAnimatedAsset(dir.file, p.size, true)
	if clipData == nil || len(clipData.frames) == 0 {
		return
	}
	idx := clipFrameIndexAt(clipData, atlasClip{Loop: true}, nowMS-p.brain.WalkDirEnteredAtMS())
	if idx < 0 {
		return
	}
	p.animBase = ""
	p.setFrameImage(fmt.Sprintf("%s#%d", dir.file, idx), clipData.frames[idx])
}

// syncFrame 根据状态展示层 / 大脑状态 / 待机动画选择当前外观帧。
func (p *petWindow) syncFrame(nowMS int64) {
	mode := p.brain.Mode()
	if mode == modeDragging {
		p.showFrame(nowMS, liftedFrame)
		return
	}
	if layer, ok := p.display.ActiveFrame(nowMS); ok && layer.Frame != "" {
		p.showFrame(nowMS, layer.Frame)
		return
	}
	switch mode {
	case modeFreeMove, modeMouseFollow, modeShopSeek:
		p.showWalkFrame(nowMS)
	case modeKeyEcho:
		// 按键展示是本体的一种外观状态：按键未到达前先保持待机朝向帧，
		// 有按键时本体图片直接切换为键帽图像（不叠加人物，不新建角色）。
		p.syncKeycapBody(nowMS)
		if !p.keycapShown {
			p.showFrame(nowMS, idleViews[p.brain.ViewIdx()].frame)
		}
	case modeIdle:
		if p.animator != nil {
			state := p.animator.Tick(nowMS)
			view := idleViews[p.brain.ViewIdx()]
			switch {
			case state.ActivityFrame != "":
				p.showFrame(nowMS, state.ActivityFrame)
			case state.Blink:
				p.showFrame(nowMS, view.blink)
			default:
				p.showFrame(nowMS, view.frame)
			}
		}
	case modeStateDisplay:
		// 仅文字展示（如语音状态）时保持当前帧
	}
}

// CancelBehaviorForInterrupt 立即结束当前随机行为（打开面板 / 菜单 / 截屏 / 输入等）。
func (p *petWindow) CancelBehaviorForInterrupt() {
	if p.brain == nil {
		return
	}
	nowMS := nowMillis()
	p.brain.Interrupt(nowMS)
	p.applyBrainEvents(nowMS, p.brain.TakeEvents())
	p.syncFrame(nowMS)
}

// handlePetEffect 处理窗口消息触发的交互动效。
func (p *petWindow) handlePetEffect(kind petEffectKind) {
	if p.effects == nil {
		return
	}
	p.effects.trigger(kind, nowMillis(), p.size)
}

// triggerEffect 在窗口线程触发交互动效（需在窗口线程调用）。
func (p *petWindow) triggerEffect(kind petEffectKind) {
	if p.effects == nil {
		return
	}
	nowMS := nowMillis()
	p.effects.trigger(kind, nowMS, p.size)
	p.redrawCurrentFrame(nowMS)
}

// ensureTickCadence 在移动 / 键帽淡出 / 粒子动效期间切到 60fps，其余回落 30fps。
func (p *petWindow) ensureTickCadence(fast bool) {
	want := tickIntervalMS
	if fast {
		want = fastTickMS
	}
	if p.tickIntervalMS == want {
		return
	}
	p.tickIntervalMS = want
	if p.hwnd != 0 {
		procSetTimer.Call(p.hwnd, 1, uintptr(want), 0)
	}
}

// currentWorkArea 获取主屏工作区（避开任务栏）。
func currentWorkArea() winRect {
	var rect winRect
	ret, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rect)), 0)
	if ret == 0 || rect.right <= rect.left || rect.bottom <= rect.top {
		rect.left = 0
		rect.top = 0
		rect.right = systemMetric(smCxScreen)
		rect.bottom = systemMetric(smCyScreen)
	}
	return rect
}
