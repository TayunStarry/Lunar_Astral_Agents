package multimodal

// model_image.go 模型图片入口的最终归一化：任何图片进入模型前都必须是 JPEG/PNG。
//
// 允许的两种例外只有「静态 JPEG」与「静态 PNG」：其余格式（WebP / GIF / BMP /
// TIFF / HEIC / AVIF …）以及 APNG、动态 WebP、多帧 GIF 一律取首帧后重编码为 JPEG。
// 重编码会压平 alpha 到白底（不能按黑底压平，否则透明底的线稿/贴纸会变成全黑图），
// 并把长边限制在 maxSide 内。
//
// 这个函数用于模型传输层的统一入口；仓库内任何直接拼 image_url 的旁路
// （记忆标签、桌面截图、思维链图片引用等）都在这里被兜住。

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"

	"github.com/chai2010/webp"
	"github.com/disintegration/imaging"

	"LunarSubsystem/LunarHarness/engine/config"
)

// NormalizeModelImage 把任意图片字节归一化为模型可消费的 JPEG/PNG。
//
// 已是静态 JPEG/PNG 且长边不超过 maxSide 时原样返回，避免无谓重编码；
// 其他情况返回 image/jpeg。maxSide <= 0 时使用 config.VisionMaxSide。
func NormalizeModelImage(raw []byte, maxSide int) ([]byte, string, error) {
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("图片数据为空")
	}
	if maxSide <= 0 {
		maxSide = config.VisionMaxSide
	}
	if maxSide <= 0 {
		maxSide = 1080
	}

	format := detectImageFormat(raw)
	animated := IsAnimatedImage(raw)
	if !animated && (format == "jpeg" || format == "png") {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil &&
			cfg.Width > 0 && cfg.Height > 0 &&
			cfg.Width <= maxSide && cfg.Height <= maxSide {
			return raw, "image/" + format, nil
		}
	}

	src, err := decodeModelImage(raw, format)
	if err != nil {
		return nil, "", err
	}
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return nil, "", fmt.Errorf("图片尺寸无效: %dx%d", width, height)
	}
	if width > maxSide || height > maxSide {
		scale := math.Min(float64(maxSide)/float64(width), float64(maxSide)/float64(height))
		src = imaging.Resize(src, int(math.Round(float64(width)*scale)), int(math.Round(float64(height)*scale)), imaging.Lanczos)
	}

	work := FlattenOnWhite(src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, work, &jpeg.Options{Quality: config.JPEGQuality}); err != nil {
		return nil, "", fmt.Errorf("模型图片编码失败: %w", err)
	}
	return buf.Bytes(), "image/jpeg", nil
}

// decodeModelImage 按格式解码首帧；WebP 优先走 ffmpeg（与用户侧编解码链一致），
// ffmpeg 不可用或失败时回退到 Go 解码器，保证离线环境仍能出图。
func decodeModelImage(raw []byte, format string) (image.Image, error) {
	switch format {
	case "webp":
		if img, err := decodeViaFFmpeg(raw, ".webp"); err == nil {
			return img, nil
		}
		return webp.Decode(bytes.NewReader(raw))
	case "gif":
		if animated := IsAnimatedImage(raw); animated {
			if img, err := decodeViaFFmpeg(raw, ".gif"); err == nil {
				return img, nil
			}
		}
		if img, err := gif.Decode(bytes.NewReader(raw)); err == nil {
			return img, nil
		}
		return imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true))
	case "png":
		// APNG：Go 解码只能取首帧，符合模型只看静态图的口径。
		return imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true))
	case "jpeg":
		return imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true))
	default:
		if img, err := imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true)); err == nil {
			return img, nil
		}
		return decodeViaFFmpeg(raw, ".bin")
	}
}

// isJPEGBytes 判断文件头是否为 JPEG（SOI + 后续 marker）。
func isJPEGBytes(raw []byte) bool {
	return len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF
}

// decodeViaFFmpeg 把内存图片写到临时文件后交给 ffmpeg 取首帧转 PNG。
// 临时文件带正确扩展名，ffmpeg 探测失败时仍可按容器头识别。
func decodeViaFFmpeg(raw []byte, ext string) (image.Image, error) {
	path, err := writeTempImage(raw, ext)
	if err != nil {
		return nil, err
	}
	defer os.Remove(path)
	pngBytes, err := transcodeImageToPNG(path)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(pngBytes))
}

// FlattenOnWhite 把任意图片压平到白底，丢掉 alpha。
//
// JPEG 不支持透明通道：若直接编码 NRGBA，透明像素会按黑色写入，透明底的表情包/
// 线稿会整张变黑。所有写 JPEG 的模型侧出口都必须先经这里。
func FlattenOnWhite(src image.Image) *image.NRGBA {
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Over)
	return dst
}
