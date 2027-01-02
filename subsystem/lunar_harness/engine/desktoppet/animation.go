package desktoppet

// animation.go 序列帧加载与待机外观动画（眨眼 / 待机小动作）。
//
// 行为状态与移动由 brain.go 统一管理；本文件只负责外观：
//   - loadPetFrame 读取内嵌静态资源并缩放缓存；
//   - loadAnimatedAsset 读取内嵌单文件动画 WebP 并按精灵尺寸缓存全部画布帧；
//   - idleAnimator 只在固定停留状态推进眨眼与非吃喝类小动作；
//   - clipFrameIndex / walkFrameIndex 按已播放时长选择动画帧。

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"LunarSubsystem/AssetsEmbed"

	"github.com/chai2010/webp"
)

// assetCacheKey 资源缓存键：资源路径@尺寸。
func assetCacheKey(assetPath string, sizeValue int) string {
	return fmt.Sprintf("%s@%d", assetPath, sizeValue)
}

// loadPetFrame 从内嵌图集读取人物帧，按人物内容边界做尺寸补偿后缓存（按 帧名@尺寸）。
func loadPetFrame(name string, sizeValue int) (*image.RGBA, error) {
	return loadPetAtlasImage(path.Join("atlas", name), sizeValue)
}

// loadPetAtlasImage 从内嵌桌宠资源读取人物帧（webp / png），按内容边界统一缩放补偿。
func loadPetAtlasImage(assetPath string, sizeValue int) (*image.RGBA, error) {
	key := assetCacheKey(assetPath, sizeValue)
	petMu.Lock()
	if cached, ok := frameCache[key]; ok {
		petMu.Unlock()
		return cached, nil
	}
	petMu.Unlock()

	fsys := assets_embed.DesktoppetFS()
	data, err := fs.ReadFile(fsys, assetPath)
	if err != nil {
		return nil, err
	}
	var src image.Image
	if strings.EqualFold(path.Ext(assetPath), ".png") {
		src, err = png.Decode(bytes.NewReader(data))
	} else if isAnimatedWebP(data) {
		decoded, animErr := decodeAnimatedWebP(data)
		if animErr != nil {
			return nil, animErr
		}
		src = decoded[0].img
	} else {
		src, err = webp.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, err
	}
	bounds := straightContentBounds(src)
	dst := scalePetSprite(src, bounds, sizeValue)

	petMu.Lock()
	frameCache[key] = dst
	petMu.Unlock()
	return dst, nil
}

// cachedAnimatedAsset 只查动画缓存（命中时刷新 LRU 顺序），不在调用线程触发解码。
func cachedAnimatedAsset(assetPath string, sizeValue int) *animatedClip {
	key := assetCacheKey(assetPath, sizeValue)
	petMu.Lock()
	defer petMu.Unlock()
	clip, ok := animatedFrameCache[key]
	if !ok {
		return nil
	}
	touchAnimatedOrderLocked(key)
	return clip
}

// touchAnimatedOrderLocked 把最近使用的动画移到淘汰队列末尾（调用方需持有 petMu）。
func touchAnimatedOrderLocked(key string) {
	for index, item := range animatedFrameOrder {
		if item != key {
			continue
		}
		if index == len(animatedFrameOrder)-1 {
			return
		}
		animatedFrameOrder = append(append(animatedFrameOrder[:index], animatedFrameOrder[index+1:]...), key)
		return
	}
}

// lookupFrameByKey 只查已缓存的帧（静态帧缓存或动画虚拟键 "file#idx"），未命中返回 false。
func lookupFrameByKey(name string, sizeValue int) (*image.RGBA, bool) {
	if hash := strings.LastIndex(name, "#"); hash > 0 {
		if idx, err := strconv.Atoi(name[hash+1:]); err == nil {
			clip := cachedAnimatedAsset(name[:hash], sizeValue)
			if clip == nil || idx < 0 || idx >= len(clip.frames) {
				return nil, false
			}
			return clip.frames[idx], true
		}
	}
	key := assetCacheKey(path.Join("atlas", name), sizeValue)
	petMu.Lock()
	img, ok := frameCache[key]
	petMu.Unlock()
	return img, ok
}

// loadAnimatedAsset 读取并缓存一个动画 WebP 的画布帧与真实帧时长时间轴（已缩放到当前精灵尺寸）。
// assetPath 为相对 atlas/ 的动画文件名（扁平目录，如 pondering.webp）。
// 会同步解码全部帧，只能由后台预解码协程调用；窗口线程用 requestAnimatedAsset。
func loadAnimatedAsset(assetPath string, sizeValue int) (*animatedClip, error) {
	key := assetCacheKey(assetPath, sizeValue)
	if cached := cachedAnimatedAsset(assetPath, sizeValue); cached != nil {
		return cached, nil
	}
	petMu.Lock()
	epoch := animatedCacheEpoch
	petMu.Unlock()

	fsys := assets_embed.DesktoppetFS()
	data, err := fs.ReadFile(fsys, path.Join("atlas", assetPath))
	if err != nil {
		return nil, err
	}
	decoded, err := decodeAnimatedWebP(data)
	if err != nil {
		return nil, err
	}
	clip := &animatedClip{
		frames: make([]*image.RGBA, len(decoded)),
		starts: make([]int64, len(decoded)),
	}
	// 尺寸补偿：取整段动画全部帧的 alpha 内容并集作为统一边界，保证片段内每帧
	// 使用同一套缩放与底边对齐，人物大小一致且保留动作本身的自然起伏。
	union := image.Rectangle{}
	for i, f := range decoded {
		clip.starts[i] = clip.totalMS
		if f.duration > 0 {
			clip.totalMS += int64(f.duration)
		}
		union = unionBounds(union, straightContentBounds(f.img))
	}
	for i, f := range decoded {
		clip.frames[i] = scalePetSprite(f.img, union, sizeValue)
	}

	petMu.Lock()
	if epoch != animatedCacheEpoch {
		// 解码期间尺寸已变化并清空缓存：本次结果只在当前调用使用，不写回旧尺寸缓存。
		petMu.Unlock()
		return clip, nil
	}
	if cached, ok := animatedFrameCache[key]; ok {
		touchAnimatedOrderLocked(key)
		petMu.Unlock()
		return cached, nil
	}
	animatedFrameCache[key] = clip
	animatedFrameOrder = append(animatedFrameOrder, key)
	frameBytes := int64(sizeValue * sizeValue * 4)
	clipBytes := int64(len(clip.frames)) * frameBytes
	animatedFrameBytes += clipBytes
	// 行走动画常驻缓存：移动 / 追踪鼠标需要随时按 8 方向切换，参与淘汰会导致变向时
	// 反复重新解码，出现「已经变向但动画跟不上」。
	if isPinnedAnimatedAsset(assetPath) {
		animatedPinnedBytes += clipBytes
	}
	// 非行走动画按总字节预算淘汰最久未使用的，避免多个动作常驻占用大量内存（上限 96 MiB）。
	const animatedFrameBudget = 96 << 20
	for animatedFrameBytes-animatedPinnedBytes > animatedFrameBudget {
		victim := ""
		for _, candidate := range animatedFrameOrder {
			if candidate == key || isPinnedAnimatedAsset(assetPathFromKey(candidate)) {
				continue
			}
			victim = candidate
			break
		}
		if victim == "" {
			break
		}
		removeAnimatedOrderLocked(victim)
		if oldClip, ok := animatedFrameCache[victim]; ok {
			delete(animatedFrameCache, victim)
			if len(oldClip.frames) > 0 {
				b := oldClip.frames[0].Bounds()
				animatedFrameBytes -= int64(len(oldClip.frames)) * int64(b.Dx()*b.Dy()*4)
			}
		}
	}
	petMu.Unlock()
	return clip, nil
}

// resetAnimatedFrameCache 清空动画缓存（精灵尺寸变化后旧尺寸帧全部失效）。
func resetAnimatedFrameCache() {
	petMu.Lock()
	animatedFrameCache = map[string]*animatedClip{}
	animatedFrameOrder = nil
	animatedFrameBytes = 0
	animatedPinnedBytes = 0
	animatedPrefetching = map[string]bool{}
	animatedCacheEpoch++
	petMu.Unlock()
}

// assetPathFromKey 从缓存键（资源路径@尺寸）还原资源路径。
func assetPathFromKey(key string) string {
	if index := strings.LastIndex(key, "@"); index > 0 {
		return key[:index]
	}
	return key
}

// isPinnedAnimatedAsset 行走方向动画是否常驻缓存（8 方向行走帧不允许被动作动画挤出）。
func isPinnedAnimatedAsset(assetPath string) bool {
	for _, dir := range walkDirections {
		if dir.file == assetPath {
			return true
		}
	}
	return false
}

// removeAnimatedOrderLocked 从淘汰队列移除指定键（调用方需持有 petMu）。
func removeAnimatedOrderLocked(key string) {
	for index, item := range animatedFrameOrder {
		if item != key {
			continue
		}
		animatedFrameOrder = append(animatedFrameOrder[:index], animatedFrameOrder[index+1:]...)
		return
	}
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

// clipFrameIndexAt 按动画 WebP 内嵌帧时长计算当前帧下标；资源无有效帧时长时退回 manifest 帧间隔。
func clipFrameIndexAt(clipData *animatedClip, clip atlasClip, elapsedMS int64) int {
	if clipData == nil || len(clipData.frames) == 0 {
		return -1
	}
	if clipData.totalMS <= 0 {
		return clipFrameIndex(clip, len(clipData.frames), elapsedMS)
	}
	elapsed := elapsedMS
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed >= clipData.totalMS {
		if !clip.Loop {
			return len(clipData.frames) - 1
		}
		elapsed %= clipData.totalMS
	}
	idx := sort.Search(len(clipData.starts), func(i int) bool {
		return clipData.starts[i] > elapsed
	}) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(clipData.frames) {
		idx = len(clipData.frames) - 1
	}
	return idx
}

// clipFrameIndex 按已播放毫秒数计算动画 WebP 的当前帧下标；无帧时返回 -1。
func clipFrameIndex(clip atlasClip, frameCount int, elapsedMS int64) int {
	if frameCount <= 0 {
		return -1
	}
	frameMS := clip.FrameMs
	if frameMS <= 0 {
		frameMS = 90
	}
	if elapsedMS < 0 {
		elapsedMS = 0
	}
	idx := int(elapsedMS / int64(frameMS))
	if clip.Loop {
		idx %= frameCount
	} else if idx >= frameCount {
		idx = frameCount - 1
	}
	if idx < 0 || idx >= frameCount {
		return -1
	}
	return idx
}

// walkFrameIndex 根据方向索引、已播放时长与动画帧数计算行走帧下标。
func walkFrameIndex(dirIdx int, elapsedMS, frameMS int64, frameCount int) int {
	if frameCount <= 0 {
		return -1
	}
	if dirIdx < 0 || dirIdx >= len(walkDirections) {
		dirIdx = 0
	}
	if d := walkDirections[dirIdx].frameMS; d > 0 {
		frameMS = d
	}
	if frameMS <= 0 {
		frameMS = walkFrameMS
	}
	if elapsedMS < 0 {
		elapsedMS = 0
	}
	return int(elapsedMS/frameMS) % frameCount
}
