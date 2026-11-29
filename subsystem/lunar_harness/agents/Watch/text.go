package Watch

// text.go 从自然语言里提取视频定位信息。

import (
	"regexp"
	"strings"
)

// bvidPattern BV 号
var bvidPattern = regexp.MustCompile(`BV[0-9A-Za-z]{10}`)

// bvFrom 从文本里提取 BV 号。
func bvFrom(text string) string {
	match := bvidPattern.FindString(strings.TrimSpace(text))
	return match
}
