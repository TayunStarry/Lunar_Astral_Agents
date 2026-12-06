package selenodebridge

// think.go 思考通道兜底分流。
//
// 原生解析器（common_chat_session）在模板不可用或中途抛异常时会退化成
// 「余下内容全部按正文转发」，于是思考整段混进正文，开头还残留模板回显。
// 这里按标记把这类输出重新拆回思考与正文，保证流式实况与最终回复都不串道。

import "strings"

// splitThink 把整段混在正文里的思考拆成思考与正文两部分。
func splitThink(text string) (think, content string) {
	var t, c strings.Builder
	s := thinkStream{emit: func(kind, piece string) {
		if kind == "think" {
			t.WriteString(piece)
			return
		}
		c.WriteString(piece)
	}}
	s.write("content", text)
	s.finish()
	return t.String(), c.String()
}

// write 接收一段增量：未判定前先缓冲，判定后原样透传。
func (s *thinkStream) write(kind, text string) {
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

// finish 收尾：没等到收尾标记时，思考按思考发出，其余按正文发出。
func (s *thinkStream) finish() {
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
func (s *thinkStream) classify() {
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
func (s *thinkStream) flushThink() bool {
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
	keep := len(s.buf) - thinkMarkerTail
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
func (s *thinkStream) emitThink(text string) {
	if text != "" {
		s.emit("think", text)
	}
}

// thinkOpener 返回文本开头的思考起始标记。
func thinkOpener(text string) (string, bool) {
	for _, m := range thinkOpeners {
		if strings.HasPrefix(text, m) {
			return m, true
		}
	}
	return "", false
}

// thinkOpenerPending 判断文本是否是某个起始标记的前缀，需要继续等增量。
func thinkOpenerPending(text string) bool {
	for _, m := range thinkOpeners {
		if len(text) < len(m) && strings.HasPrefix(m, text) {
			return true
		}
	}
	return false
}

// thinkCloser 查找文本中最早的收尾标记，返回起点与标记本身。
func thinkCloser(text string) (int, string) {
	best, bestMarker := -1, ""
	for _, m := range thinkClosers {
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
