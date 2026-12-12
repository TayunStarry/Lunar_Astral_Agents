package chat

// think.go 思考通道兜底分流。
//
// 原生解析器（common_chat_session）在模板不可用或中途抛异常时会退化成
// 「余下内容全部按正文转发」，于是思考整段混进正文，开头还残留模板回显。
// 这里按标记把这类输出重新拆回思考与正文，保证流式实况、HTTP 流式增量
// 与最终回复都不串道。
//
// 判定只在流开头进行：原生解析器正常工作会先给 think，此时立即转直通；
// 只有正文以思考起始标记起头时才缓冲到收尾标记。

import "strings"

// ThinkOpeners 思考通道的起始标记，命中后标记本身一并剥掉。
//
// 顺序即匹配顺序：短标记是长标记前缀时（assistant 与 assistant\n），
// 先匹配长的才能把模板回显整段剥掉。纯词形标记必须带换行才算命中，
// 避免把「thinking 这个词……」这类正常正文误判成思考。
var ThinkOpeners = []string{
	"<|im_start|>assistant",
	"<|channel>thought",
	"assistant\r\n",
	"assistant\n",
	"thinking\r\n",
	"thinking\n",
}

// ThinkClosers 思考通道的收尾标记，命中后其后的内容才是正文。
var ThinkClosers = []string{
	"\u003c/think\u003e",
	"\u003c/thinking\u003e",
	"\u003c｜end▁of▁thinking｜\u003e",
	"<|end_of_thought|>",
	"<channel|>",
}

// ThinkMarkerTail 收尾标记的最大字节长度。
//
// 增量到达时收尾标记可能被切断，缓冲要留住这么长的尾巴才能识别。
var ThinkMarkerTail = func() int {
	max := 0
	for _, m := range ThinkClosers {
		if len(m) > max {
			max = len(m)
		}
	}
	return max
}()

// ThinkSplitter 按标记把可能混进正文的思考拆回 think / content 两个通道。
type ThinkSplitter struct {
	// emit 输出增量（kind = think / content）
	emit func(kind, text string)
	// buf 尚未判定归属的缓冲
	buf string
	// thinking 是否已确认处于思考通道
	thinking bool
	// decided 是否已判定完毕（此后所有增量直通）
	decided bool
}

// NewThinkSplitter 创建一个分流器；emit 为空时只做状态机推进（Split 用）。
func NewThinkSplitter(emit func(kind, text string)) *ThinkSplitter {
	if emit == nil {
		emit = func(string, string) {}
	}
	return &ThinkSplitter{emit: emit}
}

// Write 接收一段增量：未判定前先缓冲，判定后原样透传。
func (s *ThinkSplitter) Write(kind, text string) {
	if s.decided {
		s.emit(kind, text)
		return
	}
	// 原生解析器已经给出思考通道，说明分流正常：补发已缓冲的思考后全部直通。
	if kind == "think" {
		s.emitThink(s.buf)
		s.buf = ""
		s.thinking = false
		s.decided = true
		s.emit(kind, text)
		return
	}
	s.buf += text
	s.classify()
}

// Finish 收尾：没等到收尾标记时，思考按思考发出，其余按正文发出。
func (s *ThinkSplitter) Finish() {
	if s.decided {
		return
	}
	if s.thinking {
		s.emitThink(s.buf)
	} else {
		s.emit("content", s.buf)
	}
	s.buf = ""
	s.thinking = false
	s.decided = true
}

// classify 在未判定状态下推进状态机。
func (s *ThinkSplitter) classify() {
	for !s.decided {
		if s.thinking {
			if !s.flushThink() {
				return
			}
			continue
		}
		if opener, ok := thinkOpener(s.buf); ok {
			s.thinking = true
			s.buf = strings.TrimLeft(s.buf[len(opener):], "\r\n")
			continue
		}
		if thinkOpenerPending(s.buf) {
			return
		}
		// 开头不像思考：整段按正文发出，之后不再干预。
		s.decided = true
		s.emit("content", s.buf)
		s.buf = ""
	}
}

// flushThink 在思考状态下推进：遇到收尾标记就转到正文，否则先发出安全前缀。
// 返回 false 表示还需要更多增量。
func (s *ThinkSplitter) flushThink() bool {
	if idx, marker := thinkCloser(s.buf); idx >= 0 {
		s.emitThink(s.buf[:idx])
		rest := strings.TrimLeft(s.buf[idx+len(marker):], "\r\n")
		s.buf = ""
		s.thinking = false
		s.decided = true
		s.emit("content", rest)
		return true
	}
	// 收尾标记可能被增量切断：只保留一个标记长度的尾巴，其余按思考发出。
	keep := len(s.buf) - ThinkMarkerTail
	for keep > 0 && keep < len(s.buf) && s.buf[keep]&0xC0 == 0x80 {
		keep--
	}
	if keep > 0 {
		s.emitThink(s.buf[:keep])
		s.buf = s.buf[keep:]
	}
	return false
}

// emitThink 发出思考增量（空串不发）。
func (s *ThinkSplitter) emitThink(text string) {
	if text != "" {
		s.emit("think", text)
	}
}

// Split 把整段混在正文里的思考拆成思考与正文两部分。
func Split(text string) (think, content string) {
	var t, c strings.Builder
	s := NewThinkSplitter(func(kind, piece string) {
		if kind == "think" {
			t.WriteString(piece)
			return
		}
		c.WriteString(piece)
	})
	s.Write("content", text)
	s.Finish()
	return t.String(), c.String()
}

// thinkOpener 返回文本开头的思考起始标记。
func thinkOpener(text string) (string, bool) {
	for _, m := range ThinkOpeners {
		if strings.HasPrefix(text, m) {
			return m, true
		}
	}
	return "", false
}

// thinkOpenerPending 判断文本是否是某个起始标记的前缀，需要继续等增量。
func thinkOpenerPending(text string) bool {
	for _, m := range ThinkOpeners {
		if len(text) < len(m) && strings.HasPrefix(m, text) {
			return true
		}
	}
	return false
}

// thinkCloser 查找文本中最早的收尾标记，返回起点与标记本身。
func thinkCloser(text string) (int, string) {
	best, bestMarker := -1, ""
	for _, m := range ThinkClosers {
		idx := strings.Index(text, m)
		if idx < 0 {
			continue
		}
		if best < 0 || idx < best {
			best, bestMarker = idx, m
		}
	}
	return best, bestMarker
}
