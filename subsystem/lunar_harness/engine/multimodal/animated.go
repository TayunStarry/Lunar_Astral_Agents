package multimodal

// animated.go 动态图（GIF / APNG / 动态 WebP）识别。
//
// 只判断资源类型，不参与抽帧：动图的抽帧与普通视频一样由原生媒体层完成。

import (
	"bytes"
	"image/gif"

	"LunarSubsystem/LunarHarness/engine/persistence"
)

// maxAnimatedBytes 动态图最大输入字节数（与静态图处理保持一致的上限）
const maxAnimatedBytes = 50 * 1024 * 1024

// IsAnimatedImage 判断图片数据是否为动态图（多帧 GIF / APNG / 动态 WebP）
// 非动态图（含单帧 GIF）返回 false，由静态图链路处理
func IsAnimatedImage(imgData []byte) bool {
	if len(imgData) == 0 || len(imgData) > maxAnimatedBytes {
		return false
	}
	switch detectImageFormat(imgData) {
	case "gif":
		// GIF 帧数需完整解码统计，单帧与双帧 GIF 按静态图处理
		gifImg, err := gif.DecodeAll(bytes.NewReader(imgData))
		if err != nil {
			return false
		}
		return len(gifImg.Image) > 2
	case "png":
		return persistence.IsAnimatedPNG(imgData)
	case "webp":
		return persistence.IsAnimatedWebP(imgData)
	default:
		return false
	}
}
