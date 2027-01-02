package desktoppet

// webp_anim.go 动画 WebP（RIFF/WEBP + VP8X/ANIM/ANMF）解码。
//
// 桌宠的每个动作最终只保留一个动画 WebP 文件。静态帧仍由 chai2010/webp 解码；
// 动画文件按 ANMF 帧头做画布合成（支持帧偏移、裁剪、透明混合与背景清除），
// 每帧输出整张透明画布的 RGBA 图（straight alpha，与单帧 WebP 解码一致）。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"

	"github.com/chai2010/webp"
)

// animatedWebP 一帧合成结果。
type animatedWebPFrame struct {
	img      *image.RGBA
	duration int // 毫秒
}

// isAnimatedWebP 判断字节流是否为动画 WebP（存在 ANIM 与 ANMF 块）。
func isAnimatedWebP(data []byte) bool {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return false
	}
	hasAnim := false
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if sz < 0 || pos+8+sz > len(data) {
			return false
		}
		if id == "ANIM" {
			hasAnim = true
		}
		if id == "ANMF" && hasAnim {
			return true
		}
		pos += 8 + sz + (sz & 1)
	}
	return false
}

func le24(b []byte) int {
	return int(b[0]) | int(b[1])<<8 | int(b[2])<<16
}

func appendChunk(dst []byte, id string, payload []byte) []byte {
	dst = append(dst, id...)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
	dst = append(dst, sz[:]...)
	dst = append(dst, payload...)
	if len(payload)&1 == 1 {
		dst = append(dst, 0)
	}
	return dst
}

// rebuildStaticWebP 把 ANMF 内的帧数据重新封装成静态 WebP，交给 libwebp 解码。
func rebuildStaticWebP(frameData []byte, w, h int) ([]byte, error) {
	if len(frameData) < 8 {
		return nil, errors.New("webp anim: 帧数据为空")
	}
	// 带 Alpha 的 lossy 帧以 ALPH 块开头，需要补 VP8X 头；VP8/VP8L 用简单容器即可。
	needsVP8X := string(frameData[:4]) == "ALPH"
	body := make([]byte, 0, len(frameData)+32)
	body = append(body, "WEBP"...)
	if needsVP8X {
		vp8x := make([]byte, 10)
		vp8x[0] = 0x10 // Alpha 标志，其余保留位为 0
		vp8x[4] = byte((w - 1) & 0xFF)
		vp8x[5] = byte(((w - 1) >> 8) & 0xFF)
		vp8x[6] = byte(((w - 1) >> 16) & 0xFF)
		vp8x[7] = byte((h - 1) & 0xFF)
		vp8x[8] = byte(((h - 1) >> 8) & 0xFF)
		vp8x[9] = byte(((h - 1) >> 16) & 0xFF)
		body = appendChunk(body, "VP8X", vp8x)
		// frameData 本身由若干 RIFF 子块构成，补齐到偶数字节。
		body = append(body, frameData...)
		if len(frameData)&1 == 1 {
			body = append(body, 0)
		}
	} else {
		body = append(body, frameData...)
		if len(frameData)&1 == 1 {
			body = append(body, 0)
		}
	}
	out := make([]byte, 0, len(body)+8)
	out = append(out, "RIFF"...)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(body)))
	out = append(out, sz[:]...)
	out = append(out, body...)
	return out, nil
}

// decodeAnimatedWebP 解码动画 WebP 为整张画布的透明 RGBA 帧序列。
func decodeAnimatedWebP(data []byte) ([]animatedWebPFrame, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, errors.New("webp anim: 非 WebP 容器")
	}
	canvasW, canvasH := 0, 0
	pos := 12
	var out []animatedWebPFrame
	canvas := image.NewRGBA(image.Rect(0, 0, 0, 0))
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if sz < 0 || pos+8+sz > len(data) {
			return nil, fmt.Errorf("webp anim: 块 %s 越界", id)
		}
		payload := data[pos+8 : pos+8+sz]
		switch id {
		case "VP8X":
			if len(payload) < 10 {
				return nil, errors.New("webp anim: VP8X 过短")
			}
			canvasW = le24(payload[4:7]) + 1
			canvasH = le24(payload[7:10]) + 1
			if canvasW <= 0 || canvasH <= 0 || canvasW > 4096 || canvasH > 4096 {
				return nil, fmt.Errorf("webp anim: 画布尺寸非法 %dx%d", canvasW, canvasH)
			}
			canvas = image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
		case "ANMF":
			if canvasW == 0 || len(payload) < 16 {
				return nil, errors.New("webp anim: 缺少 VP8X 或 ANMF 过短")
			}
			x := le24(payload[0:3]) * 2
			y := le24(payload[3:6]) * 2
			w := le24(payload[6:9]) + 1
			h := le24(payload[9:12]) + 1
			duration := le24(payload[12:15])
			flags := payload[15]
			blend := flags&0x02 == 0
			dispose := flags&0x01 != 0
			sub, err := rebuildStaticWebP(payload[16:], w, h)
			if err != nil {
				return nil, err
			}
			frameImg, err := webp.DecodeRGBA(sub)
			if err != nil {
				return nil, fmt.Errorf("webp anim: 帧解码失败: %w", err)
			}
			// 裁剪到画布范围
			rect := image.Rect(x, y, x+w, y+h).Intersect(canvas.Rect)
			if rect.Empty() {
				return nil, errors.New("webp anim: 帧区域超出画布")
			}
			if !blend {
				// 直接覆盖（包含透明像素）
				for yy := rect.Min.Y; yy < rect.Max.Y; yy++ {
					srcOff := (yy-y)*frameImg.Stride + (rect.Min.X-x)*4
					dstOff := yy*canvas.Stride + rect.Min.X*4
					copy(canvas.Pix[dstOff:dstOff+rect.Dx()*4], frameImg.Pix[srcOff:srcOff+rect.Dx()*4])
				}
			} else {
				blendFrameOver(canvas, frameImg, x, y, rect)
			}
			snap := image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
			copy(snap.Pix, canvas.Pix)
			out = append(out, animatedWebPFrame{img: snap, duration: duration})
			if dispose {
				// 清除到透明背景
				for yy := rect.Min.Y; yy < rect.Max.Y; yy++ {
					dstOff := yy*canvas.Stride + rect.Min.X*4
					clear(canvas.Pix[dstOff : dstOff+rect.Dx()*4])
				}
			}
		}
		pos += 8 + sz + (sz & 1)
	}
	if len(out) == 0 {
		return nil, errors.New("webp anim: 没有动画帧")
	}
	return out, nil
}

// blendFrameOver 将 straight-alpha 的 src 帧叠加到同样 straight-alpha 的 dst 画布上。
// 公式来自 WebP 容器规范：A = src.A + dst.A*(1-src.A/255)，
// RGB = (src.RGB*src.A + dst.RGB*dst.A*(1-src.A/255)) / A（整数运算统一乘 255）。
func blendFrameOver(dst, src *image.RGBA, ox, oy int, rect image.Rectangle) {
	for yy := rect.Min.Y; yy < rect.Max.Y; yy++ {
		srcRow := (yy - oy) * src.Stride
		dstRow := yy * dst.Stride
		for xx := rect.Min.X; xx < rect.Max.X; xx++ {
			si := srcRow + (xx-ox)*4
			di := dstRow + xx*4
			sa := int(src.Pix[si+3])
			if sa == 255 {
				copy(dst.Pix[di:di+4], src.Pix[si:si+4])
				continue
			}
			if sa == 0 {
				continue
			}
			da := int(dst.Pix[di+3])
			if da == 0 {
				copy(dst.Pix[di:di+4], src.Pix[si:si+4])
				continue
			}
			wa := sa*255 + da*(255-sa)
			if wa == 0 {
				dst.Pix[di], dst.Pix[di+1], dst.Pix[di+2], dst.Pix[di+3] = 0, 0, 0, 0
				continue
			}
			for c := 0; c < 3; c++ {
				sv := int(src.Pix[si+c])
				dv := int(dst.Pix[di+c])
				num := sv*sa*255 + dv*da*(255-sa)
				v := (num + wa/2) / wa
				if v > 255 {
					v = 255
				}
				dst.Pix[di+c] = byte(v)
			}
			a := (wa + 127) / 255
			if a > 255 {
				a = 255
			}
			dst.Pix[di+3] = byte(a)
		}
	}
}
