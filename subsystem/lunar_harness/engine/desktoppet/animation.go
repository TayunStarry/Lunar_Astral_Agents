package desktoppet

// animation.go 序列帧加载与待机 / 眨眼 / 小动作 / 8 方向行走的状态机。

import (
	"bytes"
	"fmt"
	"image"
	"io/fs"
	"math/rand"
	"path"
	"time"

	"LunarSubsystem/AssetsEmbed"

	"github.com/chai2010/webp"
	xdraw "golang.org/x/image/draw"
)

// loadPetFrame 从内嵌资源读取帧并缩放到当前尺寸（按 帧名@尺寸 缓存）。
func loadPetFrame(name string, sizeValue int) (*image.RGBA, error) {
	key := fmt.Sprintf("%s@%d", name, sizeValue)
	petMu.Lock()
	if cached, ok := frameCache[key]; ok {
		petMu.Unlock()
		return cached, nil
	}
	petMu.Unlock()

	fsys := assets_embed.FrontendFS()
	data, err := fs.ReadFile(fsys, path.Join("lunar.atlas_engine/atlas", name))
	if err != nil {
		return nil, err
	}
	src, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, sizeValue, sizeValue))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)

	petMu.Lock()
	frameCache[key] = dst
	petMu.Unlock()
	return dst, nil
}

// onTick 动画节拍：随机行为（键帽回显 / 追逐鼠标）+ 待机转向 / 眨眼 / 小动作 / 8 方向行走。
func (p *petWindow) onTick() {
	now := time.Now()
	nowMS := now.UnixMilli()
	if p.lastTick.IsZero() {
		p.lastTick = now
		p.nextBlink = now.Add(randomDuration(3, 7))
		p.nextView = now.Add(randomDuration(8, 16))
		p.nextActivity = now.Add(randomDuration(20, 40))
		p.nextWalk = now.Add(randomDuration(20, 35))
		return
	}
	p.lastTick = now

	// 随机行为每拍推进（拖动 / 输入 / 语音 / 覆盖帧 / 设置面板视为用户正在交互，立即结束）
	interrupt := p.dragging || p.inputVisible() || voiceRunning() || p.overrideFrame != "" || p.sizePanelVisible()
	p.tickBehavior(nowMS, interrupt)

	// 键帽叠加层淡出与清除
	if p.keycapOverlay != nil && p.keycapOverlay.update(nowMS) {
		p.renderKeycapOverlay()
	}

	// 粒子动效更新；活动期间每拍重绘
	effectsActive := false
	if p.effects != nil {
		effectsActive = p.effects.update(nowMS)
	}
	defer func() {
		if effectsActive || p.effectsWereActive {
			p.redrawCurrentFrame(nowMS)
		}
		p.effectsWereActive = effectsActive
		p.ensureTickCadence(p.chasing || effectsActive || (p.keycapOverlay != nil && p.keycapOverlay.visible()))
	}()

	// 拖动期间保持举起贴图，不推进任何动画与状态过期
	if p.dragging {
		return
	}

	// 智能体状态超时（心跳丢失）→ 收起状态文字与贴图
	if p.agentState != "" && now.After(p.agentUntil) {
		p.clearAgentState()
	}

	// 临时覆盖帧（等待回应 / 截屏反馈 / 智能体状态）优先；到期后恢复
	if p.overrideFrame != "" {
		if p.overrideUntil.IsZero() || now.Before(p.overrideUntil) {
			return
		}
		p.resumeVisual()
		return
	}

	// 追逐鼠标进行中：位置与行走帧已在 tickBehavior 内推进
	if p.chasing {
		return
	}

	if p.walking {
		p.tickWalk(now)
		return
	}

	// 小动作进行中：到点恢复待机
	if !p.activityUntil.IsZero() {
		if now.After(p.activityUntil) {
			p.activityUntil = time.Time{}
			p.activityFrame = ""
			p.setIdleFrame()
		}
		return
	}

	// 眨眼进行中：到点恢复待机
	if !p.blinkUntil.IsZero() {
		if now.After(p.blinkUntil) {
			p.blinkUntil = time.Time{}
			p.setIdleFrame()
		}
		return
	}

	if now.After(p.nextView) {
		p.idleView = chooseIdleView()
		p.setIdleFrame()
		p.nextView = now.Add(randomDuration(8, 16))
	}
	if now.After(p.nextBlink) {
		p.setFrame(idleViews[p.idleView].blink)
		p.blinkUntil = now.Add(blinkMS * time.Millisecond)
		p.nextBlink = now.Add(randomDuration(3, 7))
		return
	}
	if now.After(p.nextActivity) {
		if rand.Float64() < 0.25 {
			p.startActivity(now)
		}
		p.nextActivity = now.Add(randomDuration(20, 40))
		return
	}
	if now.After(p.nextWalk) {
		if rand.Float64() < 0.30 {
			p.startWalk(now)
		}
		p.nextWalk = now.Add(randomDuration(20, 35))
	}
}

func (p *petWindow) setIdleFrame() {
	p.setFrame(idleViews[p.idleView].frame)
}

// resumeVisual 结束临时覆盖：有智能体状态就恢复状态贴图，否则回到待机。
func (p *petWindow) resumeVisual() {
	p.overrideFrame = ""
	p.overrideUntil = time.Time{}
	p.overrideAgent = false
	p.walking = false
	if p.agentState != "" && p.agentFrame != "" {
		p.overrideFrame = p.agentFrame
		p.overrideUntil = p.agentUntil
		p.overrideAgent = true
		p.setFrame(p.agentFrame)
		return
	}
	p.activityUntil = time.Time{}
	p.activityFrame = ""
	p.setIdleFrame()
}

// showLifted 开始拖动时切到「被抱起」贴图，并记住拖动前的帧。
func (p *petWindow) showLifted() {
	if p.dragPrevFrame == "" {
		p.dragPrevFrame = p.currentFrame
	}
	p.setFrame(liftedFrame)
}

// restoreAfterDrag 松手后恢复：本地临时状态 > 智能体状态 > 拖动前的帧。
func (p *petWindow) restoreAfterDrag() {
	previous := p.dragPrevFrame
	p.dragPrevFrame = ""
	if p.overrideFrame != "" {
		if p.overrideAgent {
			p.resumeVisual()
			return
		}
		p.setFrame(p.overrideFrame)
		return
	}
	if previous != "" {
		p.setFrame(previous)
		return
	}
	p.setIdleFrame()
}

func (p *petWindow) startActivity(now time.Time) {
	frame := idleActivities[rand.Intn(len(idleActivities))]
	p.activityFrame = frame
	p.activityUntil = now.Add(randomDuration(activityMinMS/1000, activityMaxMS/1000))
	p.setFrame(frame)
}

func (p *petWindow) startWalk(now time.Time) {
	dir := walkDirections[rand.Intn(len(walkDirections))]
	distance := float64(p.size) * walkDistance
	targetX := p.x + int(dir.dx*distance)
	targetY := p.y + int(dir.dy*distance)
	targetX, targetY = clampPetPosition(targetX, targetY, p.size)

	p.walking = true
	p.walkFrames = dir.frames
	p.walkStart = now
	p.walkDur = time.Duration(len(dir.frames)*walkFrameMS) * time.Millisecond
	p.walkFromX, p.walkFromY = p.x, p.y
	p.walkToX, p.walkToY = targetX, targetY
	p.setFrame(dir.frames[0])
}

func (p *petWindow) tickWalk(now time.Time) {
	elapsed := now.Sub(p.walkStart)
	if p.walkDur <= 0 {
		p.walkDur = time.Millisecond
	}
	progress := float64(elapsed) / float64(p.walkDur)
	if progress > 1 {
		progress = 1
	}
	x := p.walkFromX + int(float64(p.walkToX-p.walkFromX)*progress)
	y := p.walkFromY + int(float64(p.walkToY-p.walkFromY)*progress)
	p.moveTo(x, y)

	frameIndex := int(elapsed / (walkFrameMS * time.Millisecond))
	if frameIndex >= len(p.walkFrames) {
		frameIndex = len(p.walkFrames) - 1
	}
	if frameIndex >= 0 {
		p.setFrame(p.walkFrames[frameIndex])
	}

	if elapsed >= p.walkDur {
		p.walking = false
		p.idleView = 0
		p.setIdleFrame()
		p.nextWalk = now.Add(randomDuration(20, 35))
		p.nextView = now.Add(randomDuration(8, 16))
	}
}

func chooseIdleView() int {
	total := 0.0
	for _, view := range idleViews {
		total += view.weight
	}
	roll := rand.Float64() * total
	for i, view := range idleViews {
		roll -= view.weight
		if roll <= 0 {
			return i
		}
	}
	return 0
}

func randomDuration(minSeconds, maxSeconds int) time.Duration {
	if maxSeconds <= minSeconds {
		return time.Duration(minSeconds) * time.Second
	}
	seconds := minSeconds + rand.Intn(maxSeconds-minSeconds+1)
	return time.Duration(seconds) * time.Second
}
