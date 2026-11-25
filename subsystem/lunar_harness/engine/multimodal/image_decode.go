package multimodal

// image_decode.go 静态图解码：标准库/imaging 覆盖不到的格式（HEIC / AVIF / TIFF / ICO 等）
// 先用 ffmpeg 转一帧 PNG 再解码，保证交给视觉模型的副本始终是 JPEG/PNG。

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strings"

	"github.com/chai2010/webp"
	"github.com/disintegration/imaging"
	ffmpeg "github.com/u2takey/ffmpeg-go"

	"LunarSubsystem/LunarHarness/engine/config"
)

// DecodeStaticImage 解码任意静态图片：WebP 先用 ffmpeg 取一帧 PNG（与模型侧编解码链一致），
// ffmpeg 不可用或失败时回退到 Go WebP 解码器；其余格式交给 imaging。
// 都失败时再用 ffmpeg 全格式兜底。
func DecodeStaticImage(absPath string) (image.Image, error) {
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("读取源图失败: %w", err)
	}
	if isWebPBytes(raw) {
		if img, err := decodeWebPWithFFmpeg(absPath); err == nil {
			return img, nil
		}
	}
	if img, err := decodeKnownImage(raw); err == nil {
		return img, nil
	}
	pngBytes, err := transcodeImageToPNG(absPath)
	if err != nil {
		return nil, err
	}
	return decodeKnownImage(pngBytes)
}

// decodeWebPWithFFmpeg 把 WebP 文件交给 ffmpeg 解出首帧 PNG 再读回。
func decodeWebPWithFFmpeg(absPath string) (image.Image, error) {
	pngBytes, err := transcodeImageToPNG(absPath)
	if err != nil {
		return nil, err
	}
	return decodeKnownImage(pngBytes)
}

// decodeKnownImage 用已注册的 Go 解码器解码；失败时由调用方转码兜底。
func decodeKnownImage(raw []byte) (image.Image, error) {
	if isWebPBytes(raw) {
		return webp.Decode(bytes.NewReader(raw))
	}
	return imaging.Decode(bytes.NewReader(raw), imaging.AutoOrientation(true))
}

// isWebPBytes 判断 RIFF/WEBP 文件头。
func isWebPBytes(raw []byte) bool {
	return len(raw) >= 12 && bytes.HasPrefix(raw, []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP"))
}

// transcodeImageToPNG 用 ffmpeg 取首帧转 PNG；路径走 ASCII 别名以兼容中文目录。
func transcodeImageToPNG(absPath string) ([]byte, error) {
	buf := &bytes.Buffer{}
	errBuf := &bytes.Buffer{}
	stream := ffmpeg.Input(asciiMediaPath(absPath)).
		Output("pipe:1", ffmpeg.KwArgs{
			"frames:v": "1",
			"f":        "image2pipe",
			"vcodec":   "png",
			"loglevel": "error",
		})
	if config.FfmpegPath != "" {
		stream = stream.SetFfmpegPath(config.FfmpegPath)
	}
	if err := stream.WithOutput(buf, errBuf).Run(); err != nil {
		return nil, fmt.Errorf("图片转码失败: %v %s", err, strings.TrimSpace(errBuf.String()))
	}
	if buf.Len() == 0 {
		return nil, fmt.Errorf("图片转码无输出")
	}
	return buf.Bytes(), nil
}
