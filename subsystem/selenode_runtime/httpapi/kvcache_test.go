package httpapi

// kvcache_test.go KV 缓存凭据的契约：增量追加 / 全量传入两种模式、断言校验、
// 上下文键稳定，以及「网络请求不写进程级快照」这条边界。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
)

// kvEngineStub 记录每次请求并按调用序号返回不同用量（模拟真实引擎的 token 统计）。
type kvEngineStub struct {
	calls   []capturedRequest
	prompts []int
}

// install 装上假引擎。
func (s *kvEngineStub) install(t *testing.T) {
	t.Helper()
	host.SetDirectChat(func(_ context.Context, req host.DirectRequest) (host.DirectResult, error) {
		s.calls = append(s.calls, capturedRequest{Messages: req.Messages, Params: req.Params})
		prompt := 20
		if len(s.prompts) > 0 {
			prompt = s.prompts[len(s.prompts)-1]
		}
		return host.DirectResult{
			Content:          "助手回复",
			PromptTokens:     prompt,
			CompletionTokens: 5,
			FinishReason:     "stop",
		}, nil
	})
	t.Cleanup(func() { host.SetDirectChat(nil) })
}

// messagesOf 解析捕获到的消息数组。
func messagesOf(t *testing.T, raw json.RawMessage) []map[string]any {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("messages 不是数组: %v", err)
	}
	return list
}

// decodeKV 从响应体里取 kv_cache。
func decodeKV(t *testing.T, body []byte) *kvCacheOutput {
	t.Helper()
	var resp struct {
		KVCache *kvCacheOutput `json:"kv_cache"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	return resp.KVCache
}

// TestKVAppendModeCarriesBase 增量追加：客户端只带新的一轮，服务端拼回完整上下文。
func TestKVAppendModeCarriesBase(t *testing.T) {
	resetKV(t)
	engine := &kvEngineStub{}
	engine.install(t)

	first := postChat(t, `{"messages":[
		{"role":"system","content":"你是月华"},
		{"role":"user","content":"第一问"}
	],"include_kv_cache":true}`)
	kv := decodeKV(t, first.Body.Bytes())
	if kv == nil || kv.ID == "" {
		t.Fatalf("首次调用没有返回缓存凭据: %s", first.Body.String())
	}
	if kv.CoveredTokens != 25 {
		t.Fatalf("覆盖 token 不对: %+v", kv)
	}

	second := postChat(t, `{"messages":[{"role":"user","content":"第二问"}],
		"kv_cache":{"id":"`+kv.ID+`","mode":"append","covered_tokens":25,"digest":"`+kv.Digest+`"}}`)
	if second.Code != http.StatusOK {
		t.Fatalf("追加调用失败: %d %s", second.Code, second.Body.String())
	}
	merged := messagesOf(t, engine.calls[1].Messages)
	if len(merged) != 4 {
		t.Fatalf("追加后的上下文条数不对: %d（%v）", len(merged), merged)
	}
	if merged[2]["role"] != "assistant" || merged[3]["content"] != "第二问" {
		t.Fatalf("追加顺序不对: %v", merged)
	}
	if got := string(engine.calls[1].Params["cache_key"]); got != `"`+kv.ID+`"` {
		t.Fatalf("上下文键没有延续: %s", got)
	}
	// 网络请求不写进程级快照：优先级恒为 0。
	if got := string(engine.calls[1].Params["cache_priority"]); got != "0" {
		t.Fatalf("cache_priority 不是 0: %s", got)
	}
	secondKV := decodeKV(t, second.Body.Bytes())
	if secondKV == nil || secondKV.ID != kv.ID || secondKV.Mode != "append" {
		t.Fatalf("追加后的凭据不对: %+v", secondKV)
	}
}

// TestKVFullModeUsesStableKey 全量传入：同一段对话无论重放几次都落到同一个上下文键。
func TestKVFullModeUsesStableKey(t *testing.T) {
	resetKV(t)
	engine := &kvEngineStub{}
	engine.install(t)

	body := `{"messages":[
		{"role":"system","content":"你是月华"},
		{"role":"user","content":"第一问"},
		{"role":"assistant","content":"助手回复"},
		{"role":"user","content":"第二问"}
	],"kv_cache":{"mode":"full"}}`
	for i := 0; i < 2; i++ {
		response := postChat(t, body)
		if response.Code != http.StatusOK {
			t.Fatalf("全量调用失败: %d %s", response.Code, response.Body.String())
		}
	}
	first := string(engine.calls[0].Params["cache_key"])
	second := string(engine.calls[1].Params["cache_key"])
	if first == "" || first != second {
		t.Fatalf("全量模式的上下文键不稳定: %s vs %s", first, second)
	}
	if !strings.Contains(first, kvKeyPrefix) {
		t.Fatalf("上下文键没有网络请求前缀: %s", first)
	}
}

// TestKVAppendRejectsStaleBase 凭据与基座对不上时明确报 409，客户端可据此重放。
func TestKVAppendRejectsStaleBase(t *testing.T) {
	resetKV(t)
	engine := &kvEngineStub{}
	engine.install(t)

	first := postChat(t, `{"messages":[{"role":"user","content":"第一问"}],"include_kv_cache":true}`)
	kv := decodeKV(t, first.Body.Bytes())
	if kv == nil {
		t.Fatal("首次调用没有返回缓存凭据")
	}
	cases := []string{
		`{"messages":[{"role":"user","content":"第二问"}],"kv_cache":{"id":"` + kv.ID + `","mode":"append","digest":"sha256:deadbeef"}}`,
		`{"messages":[{"role":"user","content":"第二问"}],"kv_cache":{"id":"` + kv.ID + `","mode":"append","covered_tokens":999}}`,
		`{"messages":[{"role":"user","content":"第二问"}],"kv_cache":{"id":"kv_not_exist","mode":"append"}}`,
	}
	for _, body := range cases {
		response := postChat(t, body)
		if response.Code != http.StatusConflict {
			t.Fatalf("过期凭据应回 409，实际 %d：%s", response.Code, response.Body.String())
		}
		var payload struct {
			Error *chatError `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatalf("错误响应不是合法 JSON: %v", err)
		}
		if payload.Error == nil || payload.Error.Code != "kv_cache_mismatch" {
			t.Fatalf("错误码不对: %s", response.Body.String())
		}
	}
}

// TestKVStoreEvictionAndTTL 凭据表按 LRU 与 TTL 收敛，不会无限增长。
func TestKVStoreEvictionAndTTL(t *testing.T) {
	store := newKVStore()
	now := time.Unix(1000, 0)
	store.now = func() time.Time { return now }
	for i := 0; i < kvMaxEntries+5; i++ {
		id := "kv_" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		_, err := store.Resolve(&kvCacheRequest{Mode: "full", ID: id},
			json.RawMessage(`[{"role":"user","content":"hi"}]`))
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		store.Promote(kvResolution{Messages: json.RawMessage(`[{"role":"user","content":"hi"}]`),
			CacheKey: id, Mode: "full", ID: id},
			json.RawMessage(`[{"role":"user","content":"hi"}]`),
			host.DirectResult{Content: "ok", PromptTokens: 3, CompletionTokens: 1})
	}
	if got := len(store.records); got > kvMaxEntries {
		t.Fatalf("句柄数超过上限: %d > %d", got, kvMaxEntries)
	}
	// 时间推进后旧句柄应被清理，解析时按「不存在」报错。
	now = now.Add(kvTTL + time.Minute)
	if _, err := store.Resolve(&kvCacheRequest{ID: "kv_aa", Mode: "append"},
		json.RawMessage(`[{"role":"user","content":"next"}]`)); err == nil {
		t.Fatal("过期句柄应报错")
	}
}

// TestKVTrimKeepsSystemMessages 消息条数超限时保留系统消息与最近对话。
func TestKVTrimKeepsSystemMessages(t *testing.T) {
	var list []json.RawMessage
	list = append(list, json.RawMessage(`{"role":"system","content":"人设"}`))
	for i := 0; i < 10; i++ {
		list = append(list, json.RawMessage(`{"role":"user","content":"`+string(rune('0'+i))+`"}`))
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := trimMessages(raw, 4)
	messages := messagesOf(t, trimmed)
	if len(messages) != 4 {
		t.Fatalf("裁剪后条数不对: %d", len(messages))
	}
	if messages[0]["role"] != "system" {
		t.Fatalf("系统消息被裁掉: %v", messages)
	}
	if messages[3]["content"] != "9" {
		t.Fatalf("没有保留最近的对话: %v", messages)
	}
}

// TestDigestIsStableAcrossKeyOrder 摘要按规范化键序计算，客户端换字段顺序不影响比对。
func TestDigestIsStableAcrossKeyOrder(t *testing.T) {
	a := digestMessages(json.RawMessage(`[{"content":"hi","role":"user"}]`))
	b := digestMessages(json.RawMessage(`[{"role":"user","content":"hi"}]`))
	if a != b {
		t.Fatalf("摘要不稳定: %s vs %s", a, b)
	}
}
