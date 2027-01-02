package desktoppet

import (
	"image"

	xdraw "golang.org/x/image/draw"
)

// scaleStraightRGBA 把 straight-alpha 图片缩放到 size×size，返回仍为 straight-alpha 的 RGBA。
// 桌宠解码路径（WebP / 动画 WebP / PNG）得到的字节是直通 alpha；而 xdraw 缩放与
// Over/Src 合成按预乘 alpha 处理。如果直接拿直通字节去缩放，半透明边缘会被再次
// 乘以 alpha，缩小后边缘发黑并随帧闪烁。这里先预乘到 RGBA、缩放，再反预乘回直通。
func scaleStraightRGBA(src image.Image, sizeValue int) *image.RGBA {
	nrgba := straightToNRGBA(src)
	b := nrgba.Bounds()
	w, h := b.Dx(), b.Dy()
	premul := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcRow := nrgba.PixOffset(b.Min.X, b.Min.Y+y)
		dstRow := premul.PixOffset(0, y)
		for x := 0; x < w; x++ {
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
	scaledPremul := image.NewRGBA(image.Rect(0, 0, sizeValue, sizeValue))
	xdraw.CatmullRom.Scale(scaledPremul, scaledPremul.Bounds(), premul, premul.Bounds(), xdraw.Src, nil)
	out := image.NewRGBA(image.Rect(0, 0, sizeValue, sizeValue))
	for y := 0; y < sizeValue; y++ {
		row := scaledPremul.PixOffset(0, y)
		for x := 0; x < sizeValue; x++ {
			i := row + x*4
			a := uint32(scaledPremul.Pix[i+3])
			if a == 0 {
				continue
			}
			out.Pix[i] = unpremulChannel(scaledPremul.Pix[i], a)
			out.Pix[i+1] = unpremulChannel(scaledPremul.Pix[i+1], a)
			out.Pix[i+2] = unpremulChannel(scaledPremul.Pix[i+2], a)
			out.Pix[i+3] = byte(a)
		}
	}
	return out
}

func unpremulChannel(v byte, a uint32) byte {
	c := (uint32(v)*255 + a/2) / a
	if c > 255 {
		c = 255
	}
	return byte(c)
}

// straightToNRGBA 返回直通 alpha 的 NRGBA 视图。
// 包内 WebP 解码结果（含动画帧）以直通字节存放在 RGBA 中，需要按直通解释；
// 其他图片类型（如 PNG 的 NRGBA）已经是直通格式。
func straightToNRGBA(src image.Image) *image.NRGBA {
	switch s := src.(type) {
	case *image.NRGBA:
		return s
	case *image.RGBA:
		return &image.NRGBA{Pix: s.Pix, Stride: s.Stride, Rect: s.Rect}
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Draw(dst, dst.Bounds(), src, b.Min, xdraw.Src)
	return dst
}
