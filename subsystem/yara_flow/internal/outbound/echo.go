package outbound

import (
	"fmt"
	"strings"
	"sync"
	"unicode"
)

// 私密复述检测：出站文本与本地/私聊事实的 4-gram 覆盖率超过阈值就认为可能在复述。
// 误报由影子模式观察，确认后才切 enforce。

var (
	echoMu      sync.RWMutex
	echoChecker func(targetGroup, text string) (reason string, hit bool)
)

// SetEchoChecker 注入私密复述检查器；nil 表示关闭。
func SetEchoChecker(fn func(targetGroup, text string) (reason string, hit bool)) {
	echoMu.Lock()
	echoChecker = fn
	echoMu.Unlock()
}

func currentEchoChecker() func(targetGroup, text string) (reason string, hit bool) {
	echoMu.RLock()
	defer echoMu.RUnlock()
	return echoChecker
}

const (
	echoGramSize     = 4
	echoMinOutGrams  = 4
	echoMinMatched   = 3
	echoMinCoverage  = 0.35
	echoMinFactRunes = 6
)

// EchoOverlap 判断 text 是否与某条私密事实高度重合。
// 返回命中的原因（已脱敏，只给覆盖率）与是否命中。
func EchoOverlap(text string, facts []string) (string, bool) {
	outGrams := echoGrams(text)
	if len(outGrams) < echoMinOutGrams {
		return "", false
	}
	best := 0.0
	for _, fact := range facts {
		if len([]rune(strings.TrimSpace(fact))) < echoMinFactRunes {
			continue
		}
		factGrams := echoGrams(fact)
		if len(factGrams) == 0 {
			continue
		}
		matched := 0
		for g := range outGrams {
			if _, ok := factGrams[g]; ok {
				matched++
			}
		}
		if matched < echoMinMatched {
			continue
		}
		coverage := float64(matched) / float64(len(outGrams))
		if coverage > best {
			best = coverage
		}
	}
	if best >= echoMinCoverage {
		return fmt.Sprintf("与私聊事实重合 %.0f%%", best*100), true
	}
	return "", false
}

// echoGrams 归一化（去掉空白/标点/符号、转小写）后取 n-gram 集合。
func echoGrams(text string) map[string]struct{} {
	runes := make([]rune, 0, len(text))
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		runes = append(runes, unicode.ToLower(r))
	}
	out := make(map[string]struct{}, len(runes))
	if len(runes) < echoGramSize {
		return out
	}
	for i := 0; i+echoGramSize <= len(runes); i++ {
		out[string(runes[i:i+echoGramSize])] = struct{}{}
	}
	return out
}
