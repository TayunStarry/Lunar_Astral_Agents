package Vision

// vision.go 静态图片引用：原图 URL + 句柄。
//
// 缩放、压白底与句柄叠印统一由原生引擎媒体层在发送时完成；
// Go 侧不再生成视觉副本，也不再维护视觉副本缓存。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/resource"
)

// resourceVisionURI 返回静态图片的原始资源地址（相对本机读取端点）。
func resourceVisionURI(res resource.Resource) string {
	if path := strings.TrimSpace(res.BlobPath); path != "" {
		return resource.FileReadURL(path)
	}
	return strings.TrimSpace(res.URL)
}
