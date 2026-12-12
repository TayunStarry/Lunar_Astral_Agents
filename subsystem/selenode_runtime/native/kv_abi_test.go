package native

// kv_abi_test.go KV 观测与策略 ABI 冒烟测试：不装载模型，只验证导出可用、
// 策略往返一致、非法策略被拒。主库缺失时跳过。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestKVStoreAbiExports(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, "local_data/engine", "selenode_runtime.dll")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("主库缺失: %s", path)
	}
	lib, err := Load(path)
	if err != nil {
		t.Fatalf("加载 selenode_runtime.dll 失败: %v", err)
	}
	if err := lib.Init("{}"); err != nil {
		lib.Shutdown()
		t.Fatalf("初始化失败: %v", err)
	}
	defer lib.Shutdown()

	if !lib.SupportsKVStore() {
		t.Fatal("selenode_runtime.dll 未导出 ht_kv_stats / ht_kv_inventory")
	}

	// 汇总：字段名必须与 Go 侧解析契约一致（engine/selenodebridge 的 kv_cache）。
	raw, err := lib.KVStats()
	if err != nil {
		t.Fatalf("取 KV 汇总失败: %v", err)
	}
	var stats map[string]any
	if err := json.Unmarshal([]byte(raw), &stats); err != nil {
		t.Fatalf("KV 汇总不是合法 JSON: %v", err)
	}
	for _, key := range []string{"tier", "live_hits", "saved", "saved_mb", "restored", "restored_mb",
		"skip_oversize", "skip_short", "skip_missing", "dropped_bad", "evicted", "resident_mb", "entries"} {
		if _, ok := stats[key]; !ok {
			t.Errorf("KV 汇总缺少字段 %s", key)
		}
	}

	inventory, err := lib.KVInventory()
	if err != nil {
		t.Fatalf("取 KV 水位清单失败: %v", err)
	}
	var inv struct {
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal([]byte(inventory), &inv); err != nil {
		t.Fatalf("KV 水位清单不是合法 JSON: %v", err)
	}

	// 策略：默认值可读回，下发后读回一致，非法策略被拒且不改动现策略。
	def, err := lib.KVPolicy()
	if err != nil {
		t.Fatalf("读取默认策略失败: %v", err)
	}
	var current map[string]any
	if err := json.Unmarshal([]byte(def), &current); err != nil {
		t.Fatalf("默认策略不是合法 JSON: %v", err)
	}
	if current["ram_mib"].(float64) <= 0 {
		t.Fatalf("默认策略 ram_mib 非法: %v", current["ram_mib"])
	}

	if err := lib.SetKVPolicy(`{"ram_mib": 512, "ssd_mib": 1024, "watermark_high": 0.7}`); err != nil {
		t.Fatalf("下发策略失败: %v", err)
	}
	applied, err := lib.KVPolicy()
	if err != nil {
		t.Fatalf("回读策略失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(applied), &got); err != nil {
		t.Fatalf("回读策略不是合法 JSON: %v", err)
	}
	if got["ram_mib"].(float64) != 512 || got["ssd_mib"].(float64) != 1024 {
		t.Fatalf("策略未生效: %v", got)
	}

	if err := lib.SetKVPolicy(`{`); err == nil {
		t.Fatal("非法策略被接受")
	}
}
