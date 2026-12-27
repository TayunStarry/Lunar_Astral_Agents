package Watch

// text.go 从自然语言里提取视频定位信息。

import (
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// bvFrom 从文本里提取 BV 号。
func bvFrom(text string) string {
	return textutil.ExtractBVID(text)
}
