package desktoppet

// food_icon.go 嵌入食物 WebP 图标加载、缩放缓存、BGRA 合成与投喂飞行图标生成。

import (
	"bytes"
	"fmt"
	"image"
	"io/fs"
	"math"
	"sync"

	"LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"github.com/chai2010/webp"
	xdraw "golang.org/x/image/draw"
)

var (
	foodIconMu    sync.Mutex
	foodIconCache = map[string]*image.NRGBA{}
)

// loadEmbeddedIcon 读取并缩放嵌入的 WebP 图标（按透明内容裁掉留白并等比撑满 size）；失败返回 nil。
func loadEmbeddedIcon(assetPath string, size int) *image.NRGBA {
	if size <= 0 || assetPath == "" {
		return nil
	}
	key := fmt.Sprintf("%s@%d", assetPath, size)
	foodIconMu.Lock()
	if cached, exists := foodIconCache[key]; exists {
		foodIconMu.Unlock()
		return cached
	}
	foodIconMu.Unlock()

	var icon *image.NRGBA
	data, err := readEmbeddedDesktoppetAsset(assetPath)
	if err == nil {
		decoded, decErr := webp.Decode(bytes.NewReader(data))
		if decErr == nil {
			icon = fitFoodIcon(decoded, size)
		}
	}
	foodIconMu.Lock()
	if existing, ok := foodIconCache[key]; ok {
		foodIconMu.Unlock()
		return existing
	}
	foodIconCache[key] = icon
	foodIconMu.Unlock()
	return icon
}

// loadFoodIcon 读取并缩放某种食物的嵌入 WebP 静态图标；失败返回 nil（界面会回落为文字色块）。
func loadFoodIcon(kind string, size int) *image.NRGBA {
	if size <= 0 {
		return nil
	}
	food, ok := petstate.FoodByKind(kind)
	if !ok || food.Image == "" {
		return nil
	}
	return loadEmbeddedIcon(food.Image, size)
}

// loadStallIcon 读取并缩放悬浮小摊的嵌入 WebP 徽章图标；失败返回 nil（回落为简化矢量小摊）。
func loadStallIcon(size int) *image.NRGBA {
	return loadEmbeddedIcon(stallIconAsset, size)
}

// readEmbeddedDesktoppetAsset 读取嵌入的桌宠资源文件。
func readEmbeddedDesktoppetAsset(name string) ([]byte, error) {
	return fs.ReadFile(assets_embed.DesktoppetFS(), name)
}

// fitFoodIcon 按图标可见内容裁掉透明留白，等比缩放到 size×size 画布正中（直通 alpha）。
func fitFoodIcon(src image.Image, size int) *image.NRGBA {
	if src == nil || size <= 0 {
		return nil
	}
	nrgba := straightToNRGBA(src)
	bounds := straightContentBounds(nrgba)
	if bounds.Empty() {
		bounds = nrgba.Bounds()
	}
	cw, ch := bounds.Dx(), bounds.Dy()
	if cw <= 0 || ch <= 0 {
		return nil
	}
	scale := math.Min(float64(size)/float64(cw), float64(size)/float64(ch))
	dw := int(math.Round(float64(cw) * scale))
	dh := int(math.Round(float64(ch) * scale))
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	if dw > size {
		dw = size
	}
	if dh > size {
		dh = size
	}

	// xdraw 的缩放按预乘 alpha 工作：先裁出内容区并预乘，避免半透明描边发黑。
	premul := image.NewRGBA(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		srcRow := nrgba.PixOffset(bounds.Min.X, bounds.Min.Y+y)
		dstRow := premul.PixOffset(0, y)
		for x := 0; x < cw; x++ {
			si := srcRow + x*4
			a := uint32(nrgba.Pix[si+3])
			if a == 0 {
				continue
			}
			di := dstRow + x*4
			premul.Pix[di] = byte((uint32(nrgba.Pix[si])*a + 127) / 255)
			premul.Pix[di+1] = byte((uint32(nrgba.Pix[si+1])*a + 127) / 255)
			premul.Pix[di+2] = byte((uint32(nrgba.Pix[si+2])*a + 127) / 255)
			premul.Pix[di+3] = byte(a)
		}
	}
	scaledPremul := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.CatmullRom.Scale(scaledPremul, scaledPremul.Bounds(), premul, premul.Bounds(), xdraw.Src, nil)

	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	offX := (size - dw) / 2
	offY := (size - dh) / 2
	for y := 0; y < dh; y++ {
		srcRow := scaledPremul.PixOffset(0, y)
		dstRow := out.PixOffset(offX, offY+y)
		for x := 0; x < dw; x++ {
			si := srcRow + x*4
			a := uint32(scaledPremul.Pix[si+3])
			if a == 0 {
				continue
			}
			di := dstRow + x*4
			out.Pix[di] = unpremulChannel(scaledPremul.Pix[si], a)
			out.Pix[di+1] = unpremulChannel(scaledPremul.Pix[si+1], a)
			out.Pix[di+2] = unpremulChannel(scaledPremul.Pix[si+2], a)
			out.Pix[di+3] = byte(a)
		}
	}
	return out
}

// compositeNRGBAOverBGRA 把直通 alpha 的 NRGBA 图标按 source-over 合成到直通 BGRA 画布上。
func compositeNRGBAOverBGRA(dst []byte, dstW, dstH int, src *image.NRGBA, ox, oy int) {
	if src == nil || dstW <= 0 || dstH <= 0 {
		return
	}
	b := src.Bounds()
	for sy := 0; sy < b.Dy(); sy++ {
		dy := oy + sy
		if dy < 0 || dy >= dstH {
			continue
		}
		srcRow := src.PixOffset(b.Min.X, b.Min.Y+sy)
		for sx := 0; sx < b.Dx(); sx++ {
			dx := ox + sx
			if dx < 0 || dx >= dstW {
				continue
			}
			si := srcRow + sx*4
			sa := int(src.Pix[si+3])
			if sa == 0 {
				continue
			}
			di := (dy*dstW + dx) * 4
			if di+3 >= len(dst) {
				continue
			}
			if sa == 255 {
				dst[di+0] = src.Pix[si+2]
				dst[di+1] = src.Pix[si+1]
				dst[di+2] = src.Pix[si+0]
				dst[di+3] = 255
				continue
			}
			da := int(dst[di+3])
			if da == 0 {
				dst[di+0] = src.Pix[si+2]
				dst[di+1] = src.Pix[si+1]
				dst[di+2] = src.Pix[si+0]
				dst[di+3] = byte(sa)
				continue
			}
			outA := sa + (da*(255-sa)+127)/255
			if outA <= 0 {
				outA = 1
			}
			dst[di+0] = blendStraightChannel(src.Pix[si+2], sa, dst[di+0], da, outA)
			dst[di+1] = blendStraightChannel(src.Pix[si+1], sa, dst[di+1], da, outA)
			dst[di+2] = blendStraightChannel(src.Pix[si+0], sa, dst[di+2], da, outA)
			dst[di+3] = byte(outA)
		}
	}
}

func blendStraightChannel(src byte, sa int, dst byte, da, outA int) byte {
	num := int(src)*sa*255 + int(dst)*da*(255-sa)
	den := outA * 255
	if den <= 0 {
		return src
	}
	value := (num + den/2) / den
	if value > 255 {
		value = 255
	}
	if value < 0 {
		value = 0
	}
	return byte(value)
}

// foodFlightPixels 生成投喂飞行小窗的预乘 BGRA 位图（透明底 + 居中食物图标）。
func foodFlightPixels(kind string) []byte {
	icon := loadFoodIcon(kind, shopFlyIconSize)
	if icon == nil {
		return nil
	}
	out := make([]byte, shopFlyWindowSize*shopFlyWindowSize*4)
	off := (shopFlyWindowSize - shopFlyIconSize) / 2
	b := icon.Bounds()
	for y := 0; y < b.Dy(); y++ {
		dy := off + y
		if dy < 0 || dy >= shopFlyWindowSize {
			continue
		}
		row := icon.PixOffset(b.Min.X, b.Min.Y+y)
		for x := 0; x < b.Dx(); x++ {
			dx := off + x
			if dx < 0 || dx >= shopFlyWindowSize {
				continue
			}
			si := row + x*4
			r, g, bl, a := icon.Pix[si], icon.Pix[si+1], icon.Pix[si+2], uint32(icon.Pix[si+3])
			if a == 0 {
				continue
			}
			di := (dy*shopFlyWindowSize + dx) * 4
			out[di+0] = byte(uint32(bl) * a / 255)
			out[di+1] = byte(uint32(g) * a / 255)
			out[di+2] = byte(uint32(r) * a / 255)
			out[di+3] = byte(a)
		}
	}
	return out
}
