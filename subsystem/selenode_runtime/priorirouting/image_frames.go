package priorirouting

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"os"
	"strings"
)

// PrepareImageFrames 是 PR11 引擎层的图片帧展开器：
//   - 静态图片原样转为 data URI（由 C++ 统一解码、按 PR10 预算 128–160px 缩放并嵌入）；
//   - 多帧 GIF 在引擎层用 Go 标准库逐帧合成并编码为 PNG data URI，保证“每一帧对应一个向量”
//     且不丢失帧数；其它动画格式交给 C++ 媒体层处理。
func PrepareImageFrames(input, mimeHint string) ([]string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, errors.New("图片输入为空")
	}
	// 本地文件路径：读取后按内容判断是否 GIF。
	if !strings.HasPrefix(input, "data:") && !strings.HasPrefix(input, "http://") &&
		!strings.HasPrefix(input, "https://") {
		if st, err := os.Stat(input); err == nil && !st.IsDir() {
			raw, err := os.ReadFile(input)
			if err != nil {
				return nil, err
			}
			if isGIF(raw) {
				return gifFramesToPNGDataURLs(raw)
			}
			mime := strings.TrimSpace(mimeHint)
			if mime == "" {
				mime = detectImageMime(raw)
			}
			return []string{"data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)}, nil
		}
	}
	// data URI：已编码的 data URI；解析后若为 GIF 则逐帧展开。
	if strings.HasPrefix(input, "data:") {
		comma := strings.IndexByte(input, ',')
		if comma < 0 {
			return nil, errors.New("data URI 缺少逗号分隔的负载")
		}
		header := input[len("data:"):comma]
		payload := input[comma+1:]
		if strings.Contains(strings.ToLower(header), ";base64") {
			raw, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				// 兼容无填充 base64 / URL 安全字符的紧凑写法
				raw, err = decodeBase64Loose(payload)
				if err != nil {
					return nil, errors.New("data URI base64 解码失败")
				}
			}
			if isGIF(raw) {
				return gifFramesToPNGDataURLs(raw)
			}
			return []string{input}, nil
		}
		return []string{input}, nil
	}
	// 裸 base64：优先按 base64 解码并以 data URI 送给 C++。
	if raw, err := decodeBase64Loose(input); err == nil && len(raw) >= 4 {
		if isGIF(raw) {
			return gifFramesToPNGDataURLs(raw)
		}
		mime := strings.TrimSpace(mimeHint)
		if mime == "" {
			mime = detectImageMime(raw)
		}
		return []string{"data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)}, nil
	}
	// 其余（远端 URL 等）原样交给 C++ 媒体层。
	return []string{input}, nil
}

func isGIF(raw []byte) bool {
	return len(raw) >= 6 && (string(raw[:6]) == "GIF87a" || string(raw[:6]) == "GIF89a")
}

func detectImageMime(raw []byte) string {
	if len(raw) >= 8 && raw[0] == 0x89 && raw[1] == 'P' && raw[2] == 'N' && raw[3] == 'G' {
		return "image/png"
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return "image/jpeg"
	}
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		return "image/webp"
	}
	if isGIF(raw) {
		return "image/gif"
	}
	return "image/png"
}

func decodeBase64Loose(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return raw, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// gifFramesToPNGDataURLs 逐帧合成 GIF（处理 DisposalNone / DisposalBackground / DisposalPrevious），
// 每帧铺到不透明黑色背景后编码 PNG data URI。
func gifFramesToPNGDataURLs(raw []byte) ([]string, error) {
	g, err := gif.DecodeAll(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if len(g.Image) == 0 {
		return nil, errors.New("GIF 中没有帧")
	}
	w, h := g.Config.Width, g.Config.Height
	if w <= 0 || h <= 0 {
		b := g.Image[0].Bounds()
		w, h = b.Max.X, b.Max.Y
	}
	if w <= 0 || h <= 0 {
		return nil, errors.New("GIF 画布尺寸非法")
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	var prevSnapshot *image.RGBA
	prevDisposal := byte(gif.DisposalNone)
	prevBounds := image.Rect(0, 0, 0, 0)
	out := make([]string, 0, len(g.Image))
	for i, frame := range g.Image {
		if i > 0 {
			switch prevDisposal {
			case gif.DisposalBackground:
				draw.Draw(canvas, prevBounds, image.Transparent, image.Point{}, draw.Src)
			case gif.DisposalPrevious:
				if prevSnapshot != nil {
					canvas = prevSnapshot
					prevSnapshot = nil
				}
			}
		}
		disposal := byte(gif.DisposalNone)
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		var snapshot *image.RGBA
		if disposal == gif.DisposalPrevious {
			snapshot = image.NewRGBA(canvas.Bounds())
			copy(snapshot.Pix, canvas.Pix)
		}
		// GIF 帧里透明像素不覆盖画布（draw.Over）。
		draw.Draw(canvas, frame.Bounds(), frame, frame.Bounds().Min, draw.Over)

		flat := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.RGBA{0, 0, 0, 255}), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), canvas, image.Point{}, draw.Over)
		var buf bytes.Buffer
		if err := png.Encode(&buf, flat); err != nil {
			return nil, err
		}
		out = append(out, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(buf.Bytes()))

		prevSnapshot = snapshot
		prevDisposal = disposal
		prevBounds = frame.Bounds()
	}
	return out, nil
}