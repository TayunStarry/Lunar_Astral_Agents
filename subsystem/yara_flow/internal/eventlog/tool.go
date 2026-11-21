package eventlog

import (
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/spill"
)

// ToolEventContentLimit 单条工具结果最多落多少字；全文走 spill，事件里只留预览。
const ToolEventContentLimit = 4000

// RecordToolCall 记录模型发起的一次工具调用；arguments 保留模型产出的原始 JSON。
func RecordToolCall(sessionID, turnID, callID, name, arguments string, step int) {
	appendEvent(sessionID, "tool_call", map[string]any{
		"call_id":   callID,
		"name":      name,
		"arguments": arguments,
		"step":      step,
		"turn_id":   turnID,
	})
}

// RecordToolResult 记录一次工具结果；超长正文只留预览，全文按 spill_id 取回。
func RecordToolResult(sessionID, turnID, callID, name string, ok bool, content string, startedAt time.Time, step int) {
	full := content
	contentLen := len([]rune(full))
	truncated := false
	spillID := ""
	if contentLen > ToolEventContentLimit {
		content = string([]rune(full)[:ToolEventContentLimit])
		truncated = true
		if store := spill.Default(); store != nil {
			if id, err := store.Put(full); err == nil {
				spillID = id
			} else {
				logger.Sugar.Warnw("[Spill] 大结果落盘失败，仅保留截断内容", "tool", name, "error", err)
			}
		}
	}
	fields := map[string]any{
		"call_id":     callID,
		"name":        name,
		"ok":          ok,
		"content":     content,
		"content_len": contentLen,
		"truncated":   truncated,
		"duration_ms": time.Since(startedAt).Milliseconds(),
		"step":        step,
		"turn_id":     turnID,
	}
	if spillID != "" {
		fields["spill_id"] = spillID
	}
	appendEvent(sessionID, "tool_result", fields)
}
