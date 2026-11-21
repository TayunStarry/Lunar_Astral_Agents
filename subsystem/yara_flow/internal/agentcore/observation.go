package agentcore

import "fmt"

// TruncateObservation 是工具观察截断的唯一实现。
// 保留开头（按 headRatio）和可选的结尾，中间放 marker；marker 为空时用默认文案。
// 各入口只传自己的预算，不再各写一套截断逻辑。
func TruncateObservation(text string, maxRunes int, headRatio float64, marker string) (string, bool) {
	runes := []rune(text)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return text, false
	}
	if headRatio <= 0 || headRatio > 1 {
		headRatio = 0.75
	}
	head := int(float64(maxRunes) * headRatio)
	if head < 1 {
		head = 1
	}
	tail := maxRunes - head
	if tail < 0 {
		tail = 0
	}
	if tail >= len(runes)-head {
		tail = 0
	}
	if marker == "" {
		marker = fmt.Sprintf("\n…（已压缩，原文 %d 字）…\n", len(runes))
	}
	out := string(runes[:head]) + marker
	if tail > 0 {
		out += string(runes[len(runes)-tail:])
	}
	return out, true
}
