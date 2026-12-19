//go:build windows

package desktoppet

// keycap_windows.go 键帽渲染器：使用内嵌的举牌底图 + keymap.geometry 由 GDI+ 矢量叠字，
// 沿用既定键帽外观，并带原始帧 / 缩略帧两级 LRU 缓存。

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"math"
	"sync"
	"unicode/utf8"
	"unsafe"

	"LunarSubsystem/AssetsEmbed"

	xdraw "golang.org/x/image/draw"
)

const keycapAssetDir = "lunar.desktoppet/keycap"

type keycapRawFrame struct {
	width  int
	height int
	rgba   []byte // 直通 alpha，RGBA 顺序
}

type keycapCacheKey struct {
	vk        uint32
	modifiers uint32
}

type keycapThumbKey struct {
	vk        uint32
	modifiers uint32
	thumb     int
}

type keycapRenderer struct {
	mu         sync.Mutex
	ready      bool
	keymap     *keycapKeymap
	baseWide   []byte // BGRA 直通 alpha
	baseNarrow []byte
	families   map[string]uintptr
	rawCache   map[keycapCacheKey]*keycapRawFrame
	rawOrder   []keycapCacheKey
	thumbCache map[keycapThumbKey]*keycapFrame
	thumbOrder []keycapThumbKey
}

var keycapRender = &keycapRenderer{}

const (
	keycapRawCacheCap   = 96
	keycapThumbCacheCap = 48
)

// init 解析 keymap 并解码两张牌面底图（只执行一次）。
func (r *keycapRenderer) initLocked() error {
	if r.ready {
		return nil
	}
	if r.families == nil {
		r.families = map[string]uintptr{}
	}
	if r.rawCache == nil {
		r.rawCache = map[keycapCacheKey]*keycapRawFrame{}
	}
	if r.thumbCache == nil {
		r.thumbCache = map[keycapThumbKey]*keycapFrame{}
	}
	fsys := assets_embed.FrontendFS()
	keymapData, err := fs.ReadFile(fsys, keycapAssetDir+"/keymap.json")
	if err != nil {
		return fmt.Errorf("读取键帽 keymap 失败: %w", err)
	}
	km, err := parseKeycapKeymap(keymapData)
	if err != nil {
		return fmt.Errorf("解析键帽 keymap 失败: %w", err)
	}
	if _, ok := km.plates["wide"]; !ok {
		return fmt.Errorf("键帽 keymap 缺少 wide 牌面")
	}
	if _, ok := km.plates["narrow"]; !ok {
		return fmt.Errorf("键帽 keymap 缺少 narrow 牌面")
	}
	wide, err := decodeKeycapBase(fsys, keycapAssetDir+"/keycap_wide.png", km.canvas)
	if err != nil {
		return err
	}
	narrow, err := decodeKeycapBase(fsys, keycapAssetDir+"/keycap_narrow.png", km.canvas)
	if err != nil {
		return err
	}
	r.keymap = km
	r.baseWide = wide
	r.baseNarrow = narrow
	r.ready = true
	return nil
}

// decodeKeycapBase 解码 PNG 牌面底图到直通 alpha 的 BGRA 画布。
func decodeKeycapBase(fsys fs.FS, path string, canvas int) ([]byte, error) {
	data, err := fs.ReadFile(fsys, path)
	if err != nil {
		return nil, fmt.Errorf("读取键帽底图 %s 失败: %w", path, err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("解码键帽底图 %s 失败: %w", path, err)
	}
	bounds := img.Bounds()
	if bounds.Dx() != canvas || bounds.Dy() != canvas {
		return nil, fmt.Errorf("键帽底图 %s 尺寸 %dx%d 与画布 %d 不一致", path, bounds.Dx(), bounds.Dy(), canvas)
	}
	out := make([]byte, canvas*canvas*4)
	for y := 0; y < canvas; y++ {
		for x := 0; x < canvas; x++ {
			cr, cg, cb, ca := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			off := (y*canvas + x) * 4
			out[off+0] = byte(cb >> 8)
			out[off+1] = byte(cg >> 8)
			out[off+2] = byte(cr >> 8)
			out[off+3] = byte(ca >> 8)
		}
	}
	return out, nil
}

// family 获取并缓存字体族句柄。
func (r *keycapRenderer) family(names ...string) uintptr {
	key := names[0]
	for _, name := range names {
		key += "|" + name
	}
	if family, ok := r.families[key]; ok {
		return family
	}
	family := loadFontFamily(names...)
	r.families[key] = family
	return family
}

// renderLabel 渲染标签到指定牌型，返回 512x512 直通 alpha RGBA。
func (r *keycapRenderer) renderLabel(label, plateName string) (*keycapRawFrame, error) {
	if err := r.initLocked(); err != nil {
		return nil, err
	}
	if label == "" {
		return nil, fmt.Errorf("键帽标签为空")
	}
	if plateName == "" {
		plateName = autoPlateForLabel(label)
	}
	plate, ok := r.keymap.plates[plateName]
	if !ok {
		return nil, fmt.Errorf("未知键帽牌型: %s", plateName)
	}
	var base []byte
	if plateName == "narrow" {
		base = r.baseNarrow
	} else {
		base = r.baseWide
	}
	canvas, err := newGdiCanvas(r.keymap.canvas, r.keymap.canvas)
	if err != nil {
		return nil, err
	}
	copy(canvas.pixels, base)

	ascii := true
	for i := 0; i < len(label); i++ {
		if label[i] >= 0x80 {
			ascii = false
			break
		}
	}
	var family uintptr
	if ascii {
		family = r.family("Consolas", "Segoe UI Symbol", "Segoe UI", "Arial")
	} else {
		family = r.family("Segoe UI Symbol", "Consolas", "Segoe UI", "Arial")
	}
	if family == 0 {
		canvas.dispose()
		return nil, fmt.Errorf("Windows 字体不可用（Consolas / Segoe UI Symbol / Segoe UI）")
	}

	targetW := plate.wRot * (1.0 - 2.0*plate.inset) * (r.keymap.fillRatio - 0.04)
	targetH := plate.hRot * 0.74
	capSize := 50
	if plateName == "narrow" {
		capSize = 64
	}
	if utf8.RuneCountInString(label) == 1 {
		capSize = 78
	}
	measure := func(px int) (float64, float64, bool) {
		path, bounds, ok := addTextPath(family, true, float64(px), label)
		if !ok {
			return 0, 0, false
		}
		procGdiDeletePath.Call(path)
		return float64(bounds.width), float64(bounds.height), true
	}
	lo, hi := 11, capSize
	best := -1
	for lo <= hi {
		mid := (lo + hi) / 2
		w, h, ok := measure(mid)
		if ok && w <= targetW && h <= targetH {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best < 0 {
		best = 11
	}
	path, bounds, ok := addTextPath(family, true, float64(best), label)
	if !ok {
		canvas.dispose()
		return nil, fmt.Errorf("键帽文字路径构建失败: %s", label)
	}
	// 文字边界中心对齐牌面中心，再绕牌面中心旋转牌面倾角。
	angleRad := plate.angle * math.Pi / 180.0
	cosA := math.Cos(angleRad)
	sinA := math.Sin(angleRad)
	bcx := float64(bounds.x) + float64(bounds.width)/2
	bcy := float64(bounds.y) + float64(bounds.height)/2
	dx := plate.cx - (bcx*cosA - bcy*sinA)
	dy := plate.cy - (bcx*sinA + bcy*cosA)
	var matrix uintptr
	procGdiCreateMatrix2.Call(
		f32(cosA), f32(sinA), f32(-sinA), f32(cosA), f32(dx), f32(dy),
		uintptr(unsafe.Pointer(&matrix)),
	)
	if matrix != 0 {
		procGdiTransformPath.Call(path, matrix)
		procGdiDeleteMatrix.Call(matrix)
	}
	gdiFillPath(canvas.graphics, path, argbColor(255, r.keymap.textR, r.keymap.textG, r.keymap.textB))
	procGdiDeletePath.Call(path)

	bgra := canvas.finish()
	out := &keycapRawFrame{width: r.keymap.canvas, height: r.keymap.canvas, rgba: make([]byte, len(bgra))}
	for i := 0; i+3 < len(bgra); i += 4 {
		out.rgba[i+0] = bgra[i+2]
		out.rgba[i+1] = bgra[i+1]
		out.rgba[i+2] = bgra[i+0]
		out.rgba[i+3] = bgra[i+3]
	}
	return out, nil
}

// renderVK 按虚拟键与修饰键合成键帽原始帧。
func (r *keycapRenderer) renderVK(vk, modifiers uint32) (*keycapRawFrame, error) {
	if err := r.initLocked(); err != nil {
		return nil, err
	}
	label, plateName, ok := keycapLabelForVK(r.keymap, vk, modifiers)
	if !ok {
		return nil, fmt.Errorf("未映射的虚拟键码: %d", vk)
	}
	return r.renderLabel(label, plateName)
}

// hasVK 虚拟键是否有对应键帽资源（惰性初始化 keymap）。
func (r *keycapRenderer) hasVK(vk uint32) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.initLocked(); err != nil {
		return false
	}
	return r.keymap.assetForVK(vk) != ""
}

// frameFor 获取指定缩略尺寸的预乘键帽帧（两级 LRU 缓存）。
func (r *keycapRenderer) frameFor(vk, modifiers uint32, thumb int) *keycapFrame {
	if thumb <= 0 {
		thumb = 72
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.initLocked(); err != nil {
		return nil
	}
	if r.keymap.assetForVK(vk) == "" {
		return nil
	}
	thumbKey := keycapThumbKey{vk: vk, modifiers: modifiers, thumb: thumb}
	if frame, ok := r.thumbCache[thumbKey]; ok {
		return frame
	}
	rawKey := keycapCacheKey{vk: vk, modifiers: modifiers}
	raw, ok := r.rawCache[rawKey]
	if !ok {
		var err error
		raw, err = r.renderVK(vk, modifiers)
		if err != nil {
			return nil
		}
		r.rawCache[rawKey] = raw
		r.rawOrder = append(r.rawOrder, rawKey)
		for len(r.rawOrder) > keycapRawCacheCap {
			oldest := r.rawOrder[0]
			r.rawOrder = r.rawOrder[1:]
			delete(r.rawCache, oldest)
		}
	}
	frame := resizeKeycapFrame(raw, thumb)
	if frame == nil {
		return nil
	}
	r.thumbCache[thumbKey] = frame
	r.thumbOrder = append(r.thumbOrder, thumbKey)
	for len(r.thumbOrder) > keycapThumbCacheCap {
		oldest := r.thumbOrder[0]
		r.thumbOrder = r.thumbOrder[1:]
		delete(r.thumbCache, oldest)
	}
	return frame
}

// resizeKeycapFrame 把原始键帽帧缩放到缩略尺寸并转成预乘 BGRA。
func resizeKeycapFrame(raw *keycapRawFrame, thumb int) *keycapFrame {
	src := image.NewRGBA(image.Rect(0, 0, raw.width, raw.height))
	copy(src.Pix, raw.rgba)
	dst := image.NewRGBA(image.Rect(0, 0, thumb, thumb))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	pixels := make([]byte, thumb*thumb*4)
	for y := 0; y < thumb; y++ {
		for x := 0; x < thumb; x++ {
			si := y*dst.Stride + x*4
			a := uint32(dst.Pix[si+3])
			off := (y*thumb + x) * 4
			pixels[off+0] = byte(uint32(dst.Pix[si+2]) * a / 255)
			pixels[off+1] = byte(uint32(dst.Pix[si+1]) * a / 255)
			pixels[off+2] = byte(uint32(dst.Pix[si+0]) * a / 255)
			pixels[off+3] = byte(a)
		}
	}
	return &keycapFrame{width: thumb, height: thumb, pixels: pixels}
}

// keycapThumbForPet 按桌宠当前尺寸选取键帽缩略尺寸（随桌宠缩放，限制在合理区间）。
func keycapThumbForPet(size int) int {
	thumb := int(math.Round(float64(size) * 0.46))
	if thumb < 56 {
		thumb = 56
	}
	if thumb > 128 {
		thumb = 128
	}
	return thumb
}
