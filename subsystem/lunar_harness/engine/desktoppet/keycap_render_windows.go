//go:build windows

package desktoppet

// keycap_render_windows.go 键帽帧缩略缓存、缩放与本体贴图适配。

import (
	"image"

	xdraw "golang.org/x/image/draw"
)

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

// bodyImageFor 生成桌宠本体按键展示状态使用的图像（透明底 RGBA，键帽居中占满本体）。
func (r *keycapRenderer) bodyImageFor(vk, modifiers uint32, size int) *image.RGBA {
	if size <= 0 {
		return nil
	}
	frame := r.frameFor(vk, modifiers, size)
	if frame == nil || frame.width <= 0 || frame.height <= 0 || len(frame.pixels) == 0 {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, frame.width, frame.height))
	for y := 0; y < frame.height; y++ {
		srcRow := y * frame.width * 4
		dstRow := y * img.Stride
		for x := 0; x < frame.width; x++ {
			si := srcRow + x*4
			a := uint32(frame.pixels[si+3])
			if a == 0 {
				continue
			}
			di := dstRow + x*4
			// keycapFrame 为预乘 BGRA，还原为直通 RGBA 供分层窗口绘制。
			if a == 255 {
				img.Pix[di+0] = frame.pixels[si+2]
				img.Pix[di+1] = frame.pixels[si+1]
				img.Pix[di+2] = frame.pixels[si+0]
			} else {
				img.Pix[di+0] = uint8(minUint32(255, uint32(frame.pixels[si+2])*255/a))
				img.Pix[di+1] = uint8(minUint32(255, uint32(frame.pixels[si+1])*255/a))
				img.Pix[di+2] = uint8(minUint32(255, uint32(frame.pixels[si+0])*255/a))
			}
			img.Pix[di+3] = byte(a)
		}
	}
	return img
}

func minUint32(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}

// keycapThumbForPet 按键展示作为本体外观状态时，键帽图像直接按本体尺寸渲染。
func keycapThumbForPet(size int) int {
	if size < 48 {
		size = 48
	}
	if size > 512 {
		size = 512
	}
	return size
}
