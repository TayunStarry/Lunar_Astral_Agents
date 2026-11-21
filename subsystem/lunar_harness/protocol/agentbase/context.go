package agentbase

// context.go 按智能体留存模型调用的上下文快照，供「数据导出」离线还原。
//
// 为什么只能在这里记录：链 / 引擎 / 执行体不允许自拼模型请求（见
// .trae/rules/agent-chain-boundary.md），请求 messages、回复与工具结果
// 只有基座能看到；在别处再造一份上下文既会分叉，也违反职责边界。
//
// 取舍：
//   - 每个智能体保留最近 contextHistoryCap 次调用，超过即淘汰最早的；
//   - 单次请求快照超过 contextRecordMaxBytes 时先省略内联二进制（图片/音频），
//     仍超限则只保留说明，避免把整段 base64 常驻内存；
//   - 记录的是调用时的真实快照，导出端只做排版，不重新组装请求。

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// contextRecord 环形缓冲中的一条调用记录
type contextRecord struct {
	// call 快照本体
	call ContextCall
	// size 该记录估算占用（字节）
	size int
	// key 所属缓冲键
	key string
	// live 是否仍在缓冲内（被淘汰后置 false，避免延迟完成时重复计费）
	live bool
}

// contextLog 单个智能体（或角色）的调用快照环形缓冲
type contextLog struct {
	// records 保留的快照
	records []*contextRecord
	// created 进程内累计调用次数
	created int
	// dropped 因上限淘汰的次数
	dropped int
	// bytes 当前占用估算
	bytes int
}

// contextBegin 记录一次模型调用的开始，返回待补齐的记录。
func contextBegin(agent, role string, messages any) *contextRecord {
	raw, note := captureContextMessages(messages)
	key := contextKey(agent, role)

	contextMu.Lock()
	defer contextMu.Unlock()

	log, ok := contextLogs[key]
	if !ok {
		log = &contextLog{}
		contextLogs[key] = log
	}
	log.created++
	rec := &contextRecord{
		key:  key,
		live: true,
		call: ContextCall{
			Agent:        strings.TrimSpace(agent),
			Role:         role,
			Round:        log.created,
			StartedAt:    time.Now(),
			Messages:     raw,
			MessagesNote: note,
		},
	}
	rec.size = len(raw) + len(note)
	log.records = append(log.records, rec)
	log.bytes += rec.size
	trimContextLogLocked(log)
	return rec
}

// contextFinish 补齐一次调用的回复（成功或失败都记录）。
func contextFinish(rec *contextRecord, reply Reply, err error, elapsed time.Duration) {
	if rec == nil {
		return
	}
	contextMu.Lock()
	defer contextMu.Unlock()

	rec.call.Elapsed = elapsed
	rec.call.Reasoning = reply.Reasoning
	rec.call.Content = reply.Text
	rec.call.ToolCalls = append([]ToolCall(nil), reply.ToolCalls...)
	rec.call.Usage = reply.Usage
	rec.call.FinishReason = reply.FinishReason
	if err != nil {
		rec.call.Error = err.Error()
	}

	log := contextLogs[rec.key]
	if log == nil || !rec.live {
		return
	}
	grown := len(reply.Reasoning) + len(reply.Text) + len(rec.call.Error)
	for _, call := range reply.ToolCalls {
		grown += len(call.Function.Name) + len(call.Function.Arguments)
	}
	rec.size += grown
	log.bytes += grown
	trimContextLogLocked(log)
}

// contextAttachToolResult 把工具结果挂到产生该调用的记录上。
// 不在记录中的调用（例如调用方覆盖了模型调用）直接忽略，不影响工具循环。
func contextAttachToolResult(agent, role, callID, name, content string, done bool, execErr error) {
	key := contextKey(agent, role)
	contextMu.Lock()
	defer contextMu.Unlock()

	log := contextLogs[key]
	if log == nil {
		return
	}
	for i := len(log.records) - 1; i >= 0; i-- {
		rec := log.records[i]
		if !rec.live {
			continue
		}
		found := false
		for _, call := range rec.call.ToolCalls {
			if call.ID == callID {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		result := ContextToolResult{CallID: callID, Name: name, Content: content, Done: done}
		if execErr != nil {
			result.Error = execErr.Error()
		}
		rec.call.ToolResults = append(rec.call.ToolResults, result)
		grown := len(name) + len(content) + len(result.Error)
		rec.size += grown
		log.bytes += grown
		trimContextLogLocked(log)
		return
	}
}

// ContextSnapshotFor 返回指定智能体保留的上下文快照。
// agent 为 ID；调用方未声明 Agent 时按显示名（role）兜底匹配。
func ContextSnapshotFor(agent, role string) ContextSnapshot {
	id := strings.TrimSpace(agent)
	name := strings.TrimSpace(role)

	contextMu.Lock()
	defer contextMu.Unlock()

	snap := ContextSnapshot{Agent: id, Role: name, Cap: contextHistoryCap}
	keys := make([]string, 0, len(contextLogs))
	for key := range contextLogs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		log := contextLogs[key]
		if contextLogMatches(key, id, name) {
			snap.Created += log.created
			snap.Dropped += log.dropped
		}
		for _, rec := range log.records {
			if !rec.live || !contextRecordMatches(rec, id, name) {
				continue
			}
			call := rec.call
			call.ToolCalls = append([]ToolCall(nil), call.ToolCalls...)
			call.ToolResults = append([]ContextToolResult(nil), call.ToolResults...)
			snap.Calls = append(snap.Calls, call)
		}
	}
	sort.SliceStable(snap.Calls, func(i, j int) bool {
		return snap.Calls[i].StartedAt.Before(snap.Calls[j].StartedAt)
	})
	return snap
}

// ResetContextRecords 清空全部上下文快照（测试用）。
func ResetContextRecords() {
	contextMu.Lock()
	defer contextMu.Unlock()
	contextLogs = map[string]*contextLog{}
}

// contextKey 缓冲键：优先用智能体 ID，未声明时退回角色标签。
func contextKey(agent, role string) string {
	if id := strings.TrimSpace(agent); id != "" {
		return id
	}
	return "role:" + strings.TrimSpace(role)
}

// contextRecordMatches 判断记录是否属于目标智能体。
func contextRecordMatches(rec *contextRecord, id, name string) bool {
	if id == "" {
		return true
	}
	if rec.call.Agent == id {
		return true
	}
	return rec.call.Agent == "" && name != "" && rec.call.Role == name
}

// contextLogMatches 判断缓冲键是否属于目标智能体（用于累计计数）。
func contextLogMatches(key, id, name string) bool {
	if id == "" {
		return true
	}
	if key == id {
		return true
	}
	return name != "" && key == "role:"+name
}

// trimContextLogLocked 按条数与总字节上限淘汰最早的记录（调用方需持有 contextMu）。
func trimContextLogLocked(log *contextLog) {
	for len(log.records) > contextHistoryCap || log.bytes > contextLogMaxBytes {
		if len(log.records) == 0 {
			return
		}
		oldest := log.records[0]
		log.records = log.records[1:]
		oldest.live = false
		log.bytes -= oldest.size
		if log.bytes < 0 {
			log.bytes = 0
		}
		log.dropped++
	}
}

// captureContextMessages 生成请求消息快照；超限时省略内联二进制。
func captureContextMessages(messages any) (json.RawMessage, string) {
	if messages == nil {
		return nil, "请求未携带消息"
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, "请求消息无法序列化：" + err.Error()
	}
	if len(raw) <= contextRecordMaxBytes {
		return raw, ""
	}
	if shrunk, ok := stripInlineBinary(raw); ok && len(shrunk) <= contextRecordMaxBytes {
		return shrunk, fmt.Sprintf("已省略内联二进制（原始快照 %d 字节）", len(raw))
	}
	return nil, fmt.Sprintf("请求消息过大（%d 字节），已省略快照", len(raw))
}

// stripInlineBinary 把 JSON 中的内联 data URI 替换为长度说明。
func stripInlineBinary(raw []byte) (json.RawMessage, bool) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false
	}
	if !stripInlineBinaryValue(value) {
		return nil, false
	}
	out, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return out, true
}

// stripInlineBinaryValue 递归替换内联数据，返回是否发生替换。
func stripInlineBinaryValue(value any) bool {
	changed := false
	switch node := value.(type) {
	case []any:
		for i := range node {
			if text, ok := node[i].(string); ok && isInlineDataURI(text) {
				node[i] = inlineBinaryPlaceholder(text)
				changed = true
				continue
			}
			if stripInlineBinaryValue(node[i]) {
				changed = true
			}
		}
	case map[string]any:
		for key, item := range node {
			if text, ok := item.(string); ok && isInlineDataURI(text) {
				node[key] = inlineBinaryPlaceholder(text)
				changed = true
				continue
			}
			if stripInlineBinaryValue(item) {
				changed = true
			}
		}
	}
	return changed
}

// isInlineDataURI 判断字符串是否为较长的内联 data URI。
func isInlineDataURI(text string) bool {
	return strings.HasPrefix(text, "data:") && len(text) > 256
}

// inlineBinaryPlaceholder 内联二进制的占位说明。
func inlineBinaryPlaceholder(text string) string {
	return fmt.Sprintf("[内联二进制已省略：%d 字节]", len(text))
}
