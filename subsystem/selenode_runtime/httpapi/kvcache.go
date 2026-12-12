package httpapi

// kvcache.go HTTP 面的 KV 缓存凭据。
//
// 引擎的 KV 前缀缓存活在引擎进程里，按 cache_key + 最长公共前缀复用；HTTP 客户端
// 拿不到那几百 MB 的状态字节，能携带的是「这段上下文已经算过」的凭据：
//
//   - id：上下文句柄，服务端据此把请求交给引擎同一个 cache_key；
//   - covered_tokens：该句柄覆盖的 token 数（引擎实测的 prompt + completion）；
//   - digest：被覆盖对话的摘要，用于发现「凭据与请求对不上」；
//   - messages：服务端保留的规范化对话，供增量追加时拼回完整上下文。
//
// 两种模式：
//   - append（增量追加）：客户端只带新的一轮，服务端用 id 找回基座并拼接；
//   - full（全量传入）：客户端把完整对话带回来，服务端按对话根推导同一个 id。
//
// 网络请求不参与跨调用 KV 快照：这里给引擎的 cache_priority 恒为 0，句柄只复用
// 连续调用之间的现场上下文，不进入进程级快照表。

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
)

const (
	// kvMaxEntries 句柄数量上限（超出按最近最少使用淘汰）。
	kvMaxEntries = 64
	// kvMaxMessages 单个句柄保留的消息条数上限（超出丢弃最早的对话，保留系统消息）。
	kvMaxMessages = 256
	// kvTTL 句柄闲置失效时间。
	kvTTL = 30 * time.Minute
	// kvKeyPrefix 网络请求上下文键前缀：与智能体标识区分开，避免撞名。
	kvKeyPrefix = "net_"
)

// 缓存凭据错误：调用方据此回 4xx 而不是把问题算成推理失败。
var (
	// errKVUnknown 凭据 id 不存在或已过期
	errKVUnknown = errors.New("KV 缓存凭据不存在或已过期")
	// errKVMismatch 凭据与句柄记录不一致（客户端持有的是旧基座）
	errKVMismatch = errors.New("KV 缓存凭据与上下文不一致")
)

// kvCacheRequest 客户端携带的缓存凭据。
type kvCacheRequest struct {
	// ID 上下文句柄（append 模式必填；full 模式可省略）
	ID string `json:"id"`
	// Mode append（默认）/ full
	Mode string `json:"mode"`
	// CoveredTokens 客户端认为该句柄已覆盖的 token 数（可选断言）
	CoveredTokens int `json:"covered_tokens"`
	// Digest 客户端持有的对话摘要（可选断言）
	Digest string `json:"digest"`
}

// kvCacheOutput 返回给客户端的缓存凭据。
type kvCacheOutput struct {
	// ID 上下文句柄
	ID string `json:"id"`
	// Mode 本次使用的模式（append / full）
	Mode string `json:"mode"`
	// CoveredTokens 该句柄覆盖的 token 数（引擎实测）
	CoveredTokens int `json:"covered_tokens"`
	// Digest 被覆盖对话的摘要
	Digest string `json:"digest"`
	// Messages 该句柄保留的消息条数
	Messages int `json:"messages"`
	// CachedTokens 本次请求命中前缀缓存的输入 token
	CachedTokens int `json:"cached_tokens"`
	// AppendOnly 该模型只能按纯追加方式复用上下文
	AppendOnly bool `json:"append_only,omitempty"`
}

// kvRecord 服务端保留的一条缓存凭据。
type kvRecord struct {
	id       string
	messages json.RawMessage
	covered  int
	digest   string
	updated  time.Time
	used     time.Time
	hits     int
}

// kvStore 缓存凭据表（进程内，LRU + TTL）。
type kvStore struct {
	mu      sync.Mutex
	records map[string]*kvRecord
	// now 时钟（测试替换）
	now func() time.Time
}

// kvCaches 进程级凭据表。
var kvCaches = newKVStore()

func newKVStore() *kvStore {
	return &kvStore{records: map[string]*kvRecord{}, now: time.Now}
}

// kvResolution 一次请求解析出的上下文。
type kvResolution struct {
	// Messages 实际下发给引擎的完整消息数组
	Messages json.RawMessage
	// CacheKey 引擎上下文键（空串表示不参与缓存）
	CacheKey string
	// Mode 本次模式（append / full；未携带凭据时为空）
	Mode string
	// ID 使用的句柄
	ID string
	// Base 基座消息（append 模式下为句柄里保存的对话）
	Base json.RawMessage
}

// Enabled 本次请求是否使用缓存凭据。
func (r kvResolution) Enabled() bool { return r.Mode != "" }

// Resolve 根据客户端携带的凭据还原完整上下文。
//
// spec 为 nil 表示客户端没有携带缓存：消息原样下发，不分配上下文键。
func (s *kvStore) Resolve(spec *kvCacheRequest, messages json.RawMessage) (kvResolution, error) {
	if spec == nil {
		return kvResolution{Messages: normalizeMessages(messages)}, nil
	}
	current := normalizeMessages(messages)
	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode == "" {
		mode = "append"
		if strings.TrimSpace(spec.ID) == "" {
			// 没有 id 又没指定模式：按全量传入处理（客户端把完整对话带回来了）
			mode = "full"
		}
	}
	switch mode {
	case "append":
		return s.resolveAppend(spec, current)
	case "full":
		return s.resolveFull(spec, current)
	default:
		return kvResolution{}, fmt.Errorf("kv_cache.mode 只支持 append / full，收到 %q", spec.Mode)
	}
}

// resolveAppend 增量追加：句柄里的对话 + 本次新增的消息。
func (s *kvStore) resolveAppend(spec *kvCacheRequest, current json.RawMessage) (kvResolution, error) {
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return kvResolution{}, fmt.Errorf("kv_cache.mode=append 时必须携带 kv_cache.id")
	}
	s.mu.Lock()
	rec, ok := s.lookupLocked(id)
	if ok && !s.validLocked(rec) {
		s.dropLocked(id)
		ok = false
	}
	if !ok {
		s.mu.Unlock()
		return kvResolution{}, fmt.Errorf("%w: %s", errKVUnknown, id)
	}
	// 断言：客户端持有的基座必须与服务端一致，否则拼出来的上下文是错的。
	if spec.Digest != "" && spec.Digest != rec.digest {
		s.mu.Unlock()
		return kvResolution{}, fmt.Errorf("%w: digest 不匹配（句柄 %s）", errKVMismatch, id)
	}
	if spec.CoveredTokens > 0 && spec.CoveredTokens != rec.covered {
		s.mu.Unlock()
		return kvResolution{}, fmt.Errorf("%w: covered_tokens 不匹配（句柄 %s）", errKVMismatch, id)
	}
	base := rec.messages
	rec.used = s.now()
	rec.hits++
	s.mu.Unlock()

	merged, err := joinMessages(base, current)
	if err != nil {
		return kvResolution{}, err
	}
	return kvResolution{Messages: merged, CacheKey: rec.id, Mode: "append", ID: rec.id, Base: base}, nil
}

// resolveFull 全量传入：客户端带回完整对话，按对话根推导稳定的上下文键。
func (s *kvStore) resolveFull(spec *kvCacheRequest, current json.RawMessage) (kvResolution, error) {
	id := strings.TrimSpace(spec.ID)
	cacheKey := id
	if cacheKey == "" {
		cacheKey = conversationKey(current)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// 全量传入同样要校正断言：客户端认为的覆盖量不能超过实际对话。
	if rec, ok := s.lookupLocked(cacheKey); ok && s.validLocked(rec) {
		if spec.Digest != "" && spec.Digest != rec.digest {
			return kvResolution{}, fmt.Errorf("%w: digest 与句柄 %s 的基座不一致，请按 append 模式续写或省略断言", errKVMismatch, cacheKey)
		}
		rec.used = s.now()
		rec.hits++
	}
	return kvResolution{Messages: current, CacheKey: cacheKey, Mode: "full", ID: cacheKey}, nil
}

// Promote 在推理成功后把本轮的完整对话写进凭据表，返回给客户端的凭据。
//
// messages 是实际下发给引擎的完整消息，result 是引擎回传的实测结果；
// 助手回复会被追加到对话末尾，covered_tokens 取引擎口径的 prompt + completion。
func (s *kvStore) Promote(res kvResolution, messages json.RawMessage, result host.DirectResult) *kvCacheOutput {
	if !res.Enabled() {
		return nil
	}
	full, err := appendAssistant(messages, result)
	if err != nil {
		host.Warn(module, "KV 缓存凭据写入失败: %v", err)
		return nil
	}
	full = trimMessages(full, kvMaxMessages)
	covered := result.PromptTokens + result.CompletionTokens
	digest := digestMessages(full)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	rec, ok := s.records[res.ID]
	if !ok {
		rec = &kvRecord{id: res.ID}
		s.records[res.ID] = rec
	}
	rec.messages = full
	rec.covered = covered
	rec.digest = digest
	rec.updated = now
	rec.used = now
	s.evictLocked()
	return &kvCacheOutput{
		ID:            res.ID,
		Mode:          res.Mode,
		CoveredTokens: covered,
		Digest:        digest,
		Messages:      messageCount(full),
		CachedTokens:  result.CachedTokens,
		AppendOnly:    result.AppendOnly,
	}
}

// Stats 返回凭据表概况（供 /agent/kv/caches 观测）。
func (s *kvStore) Stats() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	entries := make([]map[string]any, 0, len(s.records))
	for _, rec := range s.records {
		entries = append(entries, map[string]any{
			"id":             rec.id,
			"covered_tokens": rec.covered,
			"messages":       messageCount(rec.messages),
			"hits":           rec.hits,
			"updated_at":     rec.updated.Format(time.RFC3339),
		})
	}
	return map[string]any{
		"max_entries": kvMaxEntries,
		"ttl_seconds": int(kvTTL.Seconds()),
		"entries":     entries,
	}
}

// Release 释放一个句柄（客户端用完即弃）。
func (s *kvStore) Release(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.records[id]
	delete(s.records, id)
	return ok
}

// Reset 清空凭据表（进程停止 / 测试隔离用）。
func (s *kvStore) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = map[string]*kvRecord{}
}

func (s *kvStore) lookupLocked(id string) (*kvRecord, bool) {
	rec, ok := s.records[id]
	return rec, ok
}

func (s *kvStore) validLocked(rec *kvRecord) bool {
	return s.now().Sub(rec.used) <= kvTTL
}

func (s *kvStore) dropLocked(id string) {
	delete(s.records, id)
}

// purgeLocked 清理过期句柄。
func (s *kvStore) purgeLocked() {
	for id, rec := range s.records {
		if !s.validLocked(rec) {
			delete(s.records, id)
		}
	}
}

// evictLocked 按最近最少使用淘汰到上限以内。
func (s *kvStore) evictLocked() {
	s.purgeLocked()
	for len(s.records) > kvMaxEntries {
		var oldest *kvRecord
		for _, rec := range s.records {
			if oldest == nil || rec.used.Before(oldest.used) {
				oldest = rec
			}
		}
		if oldest == nil {
			return
		}
		delete(s.records, oldest.id)
	}
}

// normalizeMessages 校验并规范化消息数组（每条消息键序稳定，便于摘要对齐）。
func normalizeMessages(messages json.RawMessage) json.RawMessage {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil {
		return messages
	}
	out := make([]json.RawMessage, 0, len(list))
	for _, raw := range list {
		out = append(out, normalizeMessage(raw))
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return messages
	}
	return encoded
}

// normalizeMessage 把单条消息规范化成键序固定的 JSON。
func normalizeMessage(raw json.RawMessage) json.RawMessage {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return encoded
}

// joinMessages 把基座对话与新增消息拼成一个数组。
func joinMessages(base, extra json.RawMessage) (json.RawMessage, error) {
	var head, tail []json.RawMessage
	if len(base) > 0 {
		if err := json.Unmarshal(base, &head); err != nil {
			return nil, fmt.Errorf("基座对话解析失败: %w", err)
		}
	}
	if len(extra) > 0 {
		if err := json.Unmarshal(extra, &tail); err != nil {
			return nil, fmt.Errorf("messages 解析失败: %w", err)
		}
	}
	if len(head)+len(tail) == 0 {
		return nil, fmt.Errorf("messages 不能为空")
	}
	merged := make([]json.RawMessage, 0, len(head)+len(tail))
	merged = append(merged, head...)
	merged = append(merged, tail...)
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// appendAssistant 把本次生成结果追加成一条助手消息。
func appendAssistant(messages json.RawMessage, result host.DirectResult) (json.RawMessage, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil {
		return nil, fmt.Errorf("messages 解析失败: %w", err)
	}
	message := map[string]any{"role": "assistant", "content": result.Content}
	if len(result.ToolCalls) > 0 {
		var calls any
		if err := json.Unmarshal(result.ToolCalls, &calls); err == nil {
			message["tool_calls"] = calls
		}
	}
	raw, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	list = append(list, raw)
	encoded, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// trimMessages 限制保留的消息条数：系统消息常驻，其余按最近保留。
func trimMessages(messages json.RawMessage, limit int) json.RawMessage {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil {
		return messages
	}
	if limit <= 0 || len(list) <= limit {
		return messages
	}
	var systems, rest []json.RawMessage
	for _, raw := range list {
		var head struct {
			Role string `json:"role"`
		}
		if err := json.Unmarshal(raw, &head); err == nil && strings.EqualFold(head.Role, "system") {
			systems = append(systems, raw)
			continue
		}
		rest = append(rest, raw)
	}
	keep := limit - len(systems)
	if keep < 0 {
		keep = 0
	}
	if len(rest) > keep {
		rest = rest[len(rest)-keep:]
	}
	merged := append(append([]json.RawMessage{}, systems...), rest...)
	if len(merged) == 0 {
		merged = list[len(list)-1:]
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return messages
	}
	return encoded
}

// messageCount 返回消息条数（解析失败时为 0）。
func messageCount(messages json.RawMessage) int {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil {
		return 0
	}
	return len(list)
}

// digestMessages 计算对话摘要（逐条规范化后按长度前缀串联，避免拼接歧义）。
func digestMessages(messages json.RawMessage) string {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil {
		sum := sha256.Sum256(messages)
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	h := sha256.New()
	for _, raw := range list {
		norm := normalizeMessage(raw)
		fmt.Fprintf(h, "%d:", len(norm))
		h.Write(norm)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// conversationKey 按对话根推导稳定的上下文键。
//
// 取系统消息 + 第一条用户消息：同一段对话无论客户端用 full 还是 append、
// 无论重放多少次，都落到同一个引擎 cache_key 上，最长公共前缀由引擎自己判定。
func conversationKey(messages json.RawMessage) string {
	var list []json.RawMessage
	if err := json.Unmarshal(messages, &list); err != nil || len(list) == 0 {
		return kvKeyPrefix + newID()
	}
	h := sha256.New()
	for _, raw := range list {
		var msg struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		role := strings.ToLower(msg.Role)
		if role != "system" && role != "user" {
			continue
		}
		norm := normalizeMessage(raw)
		fmt.Fprintf(h, "%d:", len(norm))
		h.Write(norm)
		if role == "user" {
			break
		}
	}
	return kvKeyPrefix + hex.EncodeToString(h.Sum(nil))[:24]
}

// newID 生成句柄 id。
func newID() string {
	buf := make([]byte, 9)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
