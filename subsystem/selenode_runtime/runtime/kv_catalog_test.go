package runtime

// kv_catalog_test.go 阶段 0 验收：KV 观测进目录、控制台契约有数据、重启可对账。
//
// 需要真实引擎与权重（HT_INTEGRATION=1）。只装载最小的 default_reasoning，
// 两次同标识调用即可覆盖 live_hit 与 saved 两条关键路径。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// kvChat 发起一次带缓存标识的对话，返回原始 JSON。
func kvChat(t *testing.T, cacheKey string, priority int) string {
	t.Helper()
	req := `{"messages":[{"role":"user","content":"只回复两个字：收到"}],` +
		`"max_tokens":8,"temperature":0,"thinking":false,` +
		`"cache_key":"` + cacheKey + `","cache_priority":` + itoa(priority) + `}`
	raw, err := Chat("default_reasoning", req, nil)
	if err != nil {
		t.Fatalf("对话失败: %v", err)
	}
	return raw
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func TestKVCatalogObservability(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(root, "local_data/database/db/kv_catalog.db")
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	if err := KVCatalogError(); err != nil {
		t.Fatalf("KV 目录未启用: %v", err)
	}
	catalog := KVCatalog()
	if catalog == nil {
		t.Fatal("KV 目录为 nil")
	}

	// 第一次调用：产生 saved；响应必须带 kv_cache（控制台契约）。
	first := kvChat(t, "kv-catalog-test", 2)
	var parsed struct {
		CachedTokens int `json:"cached_tokens"`
		KVCache      *struct {
			Tier     int   `json:"tier"`
			Saved    int64 `json:"saved"`
			LiveHits int64 `json:"live_hits"`
			Entries  int   `json:"entries"`
		} `json:"kv_cache"`
	}
	if err := json.Unmarshal([]byte(first), &parsed); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if parsed.KVCache == nil {
		t.Fatal("响应缺少 kv_cache：控制台的 KV 段仍然没有数据源")
	}
	if parsed.KVCache.Tier != 2 {
		t.Fatalf("tier = %d, want 2", parsed.KVCache.Tier)
	}

	// 第二次同标识调用：命中现场 context（live_hits 增长）或快照恢复。
	second := kvChat(t, "kv-catalog-test", 2)
	if err := json.Unmarshal([]byte(second), &parsed); err != nil {
		t.Fatalf("第二次响应不是 JSON: %v", err)
	}
	if parsed.KVCache == nil {
		t.Fatal("第二次响应缺少 kv_cache")
	}
	if parsed.CachedTokens <= 0 {
		t.Fatalf("第二次调用复用 token 数 = %d，KV 未被复用", parsed.CachedTokens)
	}

	stats, ok := catalog.LastStats()
	if !ok {
		t.Fatal("KV 目录还没取到汇总读数")
	}

	// 换标识调用：上一段活动会话被 park 成快照（原生侧的落表时机就是「换人」）。
	// 这一步才有 saved 与常驻水位；同标识连续调用不会落表，这是设计而非缺陷。
	kvChat(t, "kv-catalog-test-2", 2)
	time.Sleep(300 * time.Millisecond)
	stats, ok = catalog.LastStats()
	if !ok {
		t.Fatal("KV 目录还没取到汇总读数")
	}
	if stats.Saved == 0 {
		t.Fatalf("换标识后仍未记录保存事件: %+v", stats)
	}
	if stats.Entries == 0 || stats.ResidentMB <= 0 {
		t.Fatalf("快照表水位为空: %+v", stats)
	}

	// 目录落盘：库文件存在，且模型水位与事件都有行。
	if _, err := os.Stat(catalogPath); err != nil {
		t.Fatalf("目录库未落盘: %v", err)
	}
	events, err := catalog.Events(20)
	if err != nil {
		t.Fatalf("读事件失败: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("目录里没有 KV 事件流水")
	}
	models, err := catalog.Models()
	if err != nil {
		t.Fatalf("读水位失败: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("目录里没有模型水位")
	}
}
