package broadcaster

// text_split.go 长文本切片：换行 > 句末标点 > 空白 > 定长硬切。
//
// 长度单位是 Unicode 字符（rune），不是 UTF-8 字节。切片只决定边界，不删除、
// 不省略任何正文字符（包括换行与空格），因此按顺序拼接全部片段必然还原原文。

import (
	"strings"
	"unicode"
)

// prepareTTSChunks 按触发阈值决定是否进入切片。未达阈值时原文直接走短文本路径。
func prepareTTSChunks(text string, threshold, maxChunk int) []string {
	if threshold <= 0 {
		threshold = defaultSplitThreshold
	}
	if maxChunk <= 0 {
		maxChunk = defaultMaxChunkRunes
	}
	runes := []rune(text)
	if len(runes) < threshold && len(runes) <= maxChunk {
		return []string{text}
	}
	// threshold 既是触发值，也是触发后的期望段长；maxChunk 是安全硬上限。
	// 两者取较小值，保证调低阈值能得到更细的片段，调高阈值也不会突破安全范围。
	chunkLimit := maxChunk
	if threshold < chunkLimit {
		chunkLimit = threshold
	}
	return splitTTSRunes(runes, chunkLimit)
}

// splitTTSText 是切片纯函数入口；调用方负责先归一化配置。
func splitTTSText(text string, maxChunk int) []string {
	if maxChunk <= 0 {
		maxChunk = defaultMaxChunkRunes
	}
	return splitTTSRunes([]rune(text), maxChunk)
}

func splitTTSRunes(runes []rune, maxChunk int) []string {
	if len(runes) == 0 {
		return nil
	}
	if maxChunk <= 0 {
		maxChunk = defaultMaxChunkRunes
	}
	chunks := make([]string, 0, len(runes)/maxChunk+1)
	for start := 0; start < len(runes); {
		remaining := len(runes) - start
		if remaining <= maxChunk {
			chunks = append(chunks, string(runes[start:]))
			break
		}
		end := findTTSBreak(runes, start, start+maxChunk)
		if end <= start {
			end = start + maxChunk
		}
		chunks = append(chunks, string(runes[start:end]))
		start = end
	}
	return chunks
}

// findTTSBreak 在 (start, limit] 内按优先级寻找最后一个合适断点。
func findTTSBreak(runes []rune, start, limit int) int {
	// 第一优先级：换行。取窗口内最后一个换行，尽量让每行完整。
	for i := limit - 1; i > start; i-- {
		if runes[i] == '\n' || runes[i] == '\r' {
			end := i + 1
			// CRLF 作为一个换行边界一起带上；超出本段上限时留给下一段。
			if runes[i] == '\r' && end < limit && runes[end] == '\n' {
				end++
			}
			return end
		}
	}
	// 第二优先级：句末标点。从后向前找，优先保留完整句子。
	for i := limit - 1; i > start; i-- {
		if !isSentenceEnd(runes, i) {
			continue
		}
		end := i + 1
		// 把连续句号/问号/感叹号、省略号和紧随其后的右引号/右括号留在句尾。
		for end < limit && isSentenceTail(runes[end], runes[i]) {
			end++
		}
		// 句末后的空白随上一句带走，避免下一段以空格或换行开头。
		for end < limit && unicode.IsSpace(runes[end]) {
			end++
		}
		return end
	}
	// 第三优先级：空格、制表符等空白，避免英文单词被切断。
	for i := limit - 1; i > start; i-- {
		if unicode.IsSpace(runes[i]) {
			return i + 1
		}
	}
	// 没有可用断点：由调用方按 limit 硬切。
	return limit
}

func isSentenceEnd(runes []rune, i int) bool {
	switch runes[i] {
	case '。', '！', '？', '；', '…', '!', '?', ';':
		return true
	case '.':
		// 英文句点后需要是空白、右引号/右括号或全文结束，避免随意拆开小数、网址。
		if i+1 >= len(runes) {
			return true
		}
		next := runes[i+1]
		return unicode.IsSpace(next) || isClosingQuote(next)
	default:
		return false
	}
}

func isSentenceTail(r, previous rune) bool {
	if isClosingQuote(r) {
		return true
	}
	switch r {
	case '。', '！', '？', '；', '…', '!', '?', ';':
		return true
	case '.':
		return previous == '.'
	default:
		return false
	}
}

func isClosingQuote(r rune) bool {
	switch r {
	case '"', '\'', '”', '’', '」', '』', '）', ')', ']', '】', '》':
		return true
	default:
		return false
	}
}

// joinTTSChunks 仅用于测试与自查：确认切片没有漏掉正文。
func joinTTSChunks(chunks []string) string {
	return strings.Join(chunks, "")
}
