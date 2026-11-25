package multimodal

// thumbnail.go 聊天图片缩略图：只取首帧、不叠印句柄，按内容哈希缓存。
//
// 与思维链的 VisionTransform 分开：VisionTransform 在静态图上叠印句柄，
// 且动图原样直通；聊天缩略图需要纯画面、且动图也只取首帧，避免列表默认
// 拉取整张动图。

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/bmp"
)

// VisionThumbnail 把图片字节变换为聊天缩略图（JPEG，长边不超过 side）。
// 动图只取首帧；结果按缓存路径落盘，命中时直接读回。
func VisionThumbnail(raw []byte, cacheAbsPath string, side int) ([]byte, string, bool, error) {
	if side <= 0 {
		side = config.ThumbnailDefaultSide
	}
	if side > config.ThumbnailMaxSide {
		side = config.ThumbnailMaxSide
	}
	if cached, err := os.ReadFile(cacheAbsPath); err == nil && isJPEGBytes(cached) {
		return cached, "image/jpeg", true, nil
	}

	src, err := decodeThumbnailSource(raw)
	if err != nil {
		return nil, "", false, fmt.Errorf("解码缩略图源失败: %w", err)
	}
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return nil, "", false, fmt.Errorf("图片尺寸无效: %dx%d", width, height)
	}
	if width > side || height > side {
		scale := math.Min(float64(side)/float64(width), float64(side)/float64(height))
		src = imaging.Resize(src, int(float64(width)*scale), int(float64(height)*scale), imaging.Lanczos)
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, FlattenOnWhite(src), &jpeg.Options{Quality: config.JPEGQuality}); err != nil {
		return nil, "", false, fmt.Errorf("编码缩略图失败: %w", err)
	}
	data := buf.Bytes()
	if err := os.MkdirAll(filepath.Dir(cacheAbsPath), 0o755); err == nil {
		_ = os.WriteFile(cacheAbsPath, data, 0o644)
	}
	return data, "image/jpeg", false, nil
}

// decodeThumbnailSource 解码图片首帧：与模型图片入口共用首帧解码逻辑，
// WebP 优先 ffmpeg、失败回退 Go 解码器，动图只取首帧。
func decodeThumbnailSource(raw []byte) (image.Image, error) {
	return decodeModelImage(raw, detectImageFormat(raw))
}
