package desktoppet

// animation.go 序列帧加载与待机外观动画（眨眼 / 待机小动作）。
//
// 行为状态与移动由 brain.go 统一管理；本文件只负责外观：
//   - loadPetFrame 读取内嵌资源并缩放缓存；
//   - idleAnimator 只在固定停留状态推进眨眼与非吃喝类小动作；
//   - walkFrameAt 根据方向与已播放时长选择行走帧。

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"path"
	"strings"

	"LunarSubsystem/AssetsEmbed"

	"github.com/chai2010/webp"
	xdraw "golang.org/x/image/draw"
)

// loadPetFrame 从内嵌图集读取人物帧并缩放到当前尺寸（按 帧名@尺寸 缓存）。
func loadPetFrame(name string, sizeValue int) (*image.RGBA, error) {
	return loadPetAssetImage(path.Join("lunar.atlas_engine/atlas", name), sizeValue)
}

// loadPetAssetImage 从内嵌 frontend 资源读取图片（webp / png）并缩放到指定边长。
func loadPetAssetImage(assetPath string, sizeValue int) (*image.RGBA, error) {
	key := fmt.Sprintf("%s@%d", assetPath, sizeValue)
	petMu.Lock()
	if cached, ok := frameCache[key]; ok {
		petMu.Unlock()
		return cached, nil
	}
	petMu.Unlock()

	fsys := assets_embed.FrontendFS()
	data, err := fs.ReadFile(fsys, assetPath)
	if err != nil {
		return nil, err
	}
	var src image.Image
	if strings.EqualFold(path.Ext(assetPath), ".png") {
		src, err = png.Decode(bytes.NewReader(data))
	} else {
		src, err = webp.Decode(bytes.NewReader(data))
	}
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

// idleAnimationState 待机外观动画当前结果。
type idleAnimationState struct {
	// Blink 是否处于眨眼帧。
	Blink bool
	// ActivityFrame 非空时展示待机小动作贴图。
	ActivityFrame string
}

// idleAnimator 待机外观动画（纯逻辑）。
type idleAnimator struct {
	cfg             petConfig
	rng             petRNG
	initialized     bool
	nextBlinkMS     int64
	blinkUntilMS    int64
	nextActivityMS  int64
	activityFrame   string
	activityUntilMS int64
}

func newIdleAnimator(cfg petConfig, rng petRNG) *idleAnimator {
	cfg.normalize()
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	return &idleAnimator{cfg: cfg, rng: rng}
}

// Reset 清理进行中的眨眼 / 小动作并重置计时（进入或离开待机时调用，防止残留）。
func (a *idleAnimator) Reset(nowMS int64) {
	a.initialized = false
	a.blinkUntilMS = 0
	a.activityFrame = ""
	a.activityUntilMS = 0
	a.nextBlinkMS = nowMS
	a.nextActivityMS = nowMS
}

// Tick 推进一次外观动画。
func (a *idleAnimator) Tick(nowMS int64) idleAnimationState {
	if !a.initialized {
		a.initialized = true
		a.nextBlinkMS = nowMS + uniformMS(a.rng, a.cfg.blinkMinMS, a.cfg.blinkMaxMS)
		a.nextActivityMS = nowMS + uniformMS(a.rng, a.cfg.idleActivityIntervalMinMS, a.cfg.idleActivityIntervalMaxMS)
		return idleAnimationState{}
	}
	// 小动作进行中
	if a.activityUntilMS > 0 {
		if nowMS < a.activityUntilMS {
			return idleAnimationState{ActivityFrame: a.activityFrame}
		}
		a.activityUntilMS = 0
		a.activityFrame = ""
	}
	// 眨眼进行中
	if a.blinkUntilMS > 0 {
		if nowMS < a.blinkUntilMS {
			return idleAnimationState{Blink: true}
		}
		a.blinkUntilMS = 0
	}
	if nowMS >= a.nextActivityMS {
		a.nextActivityMS = nowMS + uniformMS(a.rng, a.cfg.idleActivityIntervalMinMS, a.cfg.idleActivityIntervalMaxMS)
		if a.rng.Float64() < a.cfg.idleActivityChance {
			if len(idleActivities) > 0 {
				frame := idleActivities[a.rng.Intn(len(idleActivities))]
				a.activityFrame = frame
				a.activityUntilMS = nowMS + uniformMS(a.rng, a.cfg.idleActivityDurationMinMS, a.cfg.idleActivityDurationMaxMS)
				return idleAnimationState{ActivityFrame: frame}
			}
		}
	}
	if nowMS >= a.nextBlinkMS {
		a.nextBlinkMS = nowMS + uniformMS(a.rng, a.cfg.blinkMinMS, a.cfg.blinkMaxMS)
		a.blinkUntilMS = nowMS + a.cfg.blinkDurationMS
		return idleAnimationState{Blink: true}
	}
	return idleAnimationState{}
}

// walkFrameAt 根据方向索引与已播放时长选择行走帧。
func walkFrameAt(dirIdx int, elapsedMS, frameMS int64) string {
	if dirIdx < 0 || dirIdx >= len(walkDirections) {
		dirIdx = 0
	}
	frames := walkDirections[dirIdx].frames
	if len(frames) == 0 {
		return ""
	}
	if frameMS <= 0 {
		frameMS = walkFrameMS
	}
	if elapsedMS < 0 {
		elapsedMS = 0
	}
	idx := int(elapsedMS/frameMS) % len(frames)
	return frames[idx]
}
