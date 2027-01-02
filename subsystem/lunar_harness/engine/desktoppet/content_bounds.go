package desktoppet

// content_bounds.go 人物内容边界测量与尺寸补偿算法。
//
// 背景：桌宠不同状态帧的资源画布都是 512×512，但人物在画布中的实际占位差异
// 很大（待机帧顶满画布，行走帧只有约 420px 高、底部还悬空），直接切换状态会
// 出现人物大小骤变、上下跳动。这里按每张资源 / 每段动画的真实 alpha 内容边界
// 计算统一缩放：把内容高度映射到目标画布高度，水平居中、底边对齐，所有状态帧
// 的人物视觉大小保持一致。动画片段使用全帧并集边界计算同一套变换，避免帧间抖动。

import (
	"image"
	"math"

	xdraw "golang.org/x/image/draw"
)

// petContentAlphaThreshold 判定“人物像素”的 alpha 阈值（忽略极淡的半透明光晕）。
const petContentAlphaThreshold = 16

// straightContentBounds 计算直通 alpha 图片中人物内容的有效边界。
func straightContentBounds(img image.Image) image.Rectangle {
	nrgba := straightToNRGBA(img)
	b := nrgba.Bounds()
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			off := nrgba.PixOffset(x, y)
			if nrgba.Pix[off+3] <= petContentAlphaThreshold {
				continue
			}
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

// unionBounds 合并两个内容边界。
func unionBounds(a, b image.Rectangle) image.Rectangle {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	return a.Union(b)
}

// scalePetSprite 按内容边界把人物尺寸补偿后绘制到 size×size 画布。
//
// 规则：内容高度映射到画布高度（若内容过宽则改按宽度约束，避免裁切）；
// 水平居中、底边贴齐画布底部。同一动画的全部帧传入同一 content 边界即可
// 获得一致的缩放与对齐，不会在帧间抖动。
func scalePetSprite(src image.Image, content image.Rectangle, sizeValue int) *image.RGBA {
	if sizeValue <= 0 {
		sizeValue = defaultPetSize
	}
	if content.Empty() {
		return scaleStraightRGBA(src, sizeValue)
	}
	nrgba := straightToNRGBA(src)
	cw, ch := content.Dx(), content.Dy()
	if cw <= 0 || ch <= 0 {
		return scaleStraightRGBA(src, sizeValue)
	}

	// 裁出内容区域并预乘 alpha（缩放只处理人物区域，透明空白不参与重采样）。
	premul := image.NewRGBA(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		sy := content.Min.Y + y
		dstRow := premul.PixOffset(0, y)
		for x := 0; x < cw; x++ {
			sx := content.Min.X + x
			si := nrgba.PixOffset(sx, sy)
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

	scale := math.Min(float64(sizeValue)/float64(ch), float64(sizeValue)/float64(cw))
	dstW := int(math.Round(float64(cw) * scale))
	dstH := int(math.Round(float64(ch) * scale))
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}
	if dstW > sizeValue {
		dstW = sizeValue
	}
	if dstH > sizeValue {
		dstH = sizeValue
	}
	offsetX := (sizeValue - dstW) / 2
	offsetY := sizeValue - dstH
	dstRect := image.Rect(offsetX, offsetY, offsetX+dstW, offsetY+dstH)

	scaledPremul := image.NewRGBA(image.Rect(0, 0, sizeValue, sizeValue))
	xdraw.CatmullRom.Scale(scaledPremul, dstRect, premul, premul.Bounds(), xdraw.Src, nil)

	out := image.NewRGBA(image.Rect(0, 0, sizeValue, sizeValue))
	for y := dstRect.Min.Y; y < dstRect.Max.Y; y++ {
		for x := dstRect.Min.X; x < dstRect.Max.X; x++ {
			i := scaledPremul.PixOffset(x, y)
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
