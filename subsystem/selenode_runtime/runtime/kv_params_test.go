package runtime

// kv_params_test.go 守住「KV 预算只有一个来源」。
//
// 阶段 1 之前每个模型各带一份 kv_prefix_cache_mb：装载参数下发、原生侧各自
// configure、谁也回答不了「这台机器一共能用多少 KV」。现在预算只在 kvstore 策略
// 里（ram_mib），由 kvcache 在引擎启动时统一下发。这里拦下两条回退路径：
//   1. 装载参数里重新出现按模型的内存上限；
//   2. 策略的默认预算被改成 0（那等于全局关闭快照）。

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/kvcache"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

func TestKVPolicyIsTheOnlyBudget(t *testing.T) {
	root := repoRoot(t)
	file, err := hconfig.Load(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Skipf("跳过：读不到模型配置（%v）", err)
	}
	for _, m := range file.ActiveModels() {
		raw, err := scheduler.ParamsJSON(m)
		if err != nil {
			t.Fatalf("%s: 生成加载参数失败: %v", m.ID, err)
		}
		if strings.Contains(raw, "kv_prefix_cache") {
			t.Fatalf("%s: 加载参数仍带按模型的 KV 上限，预算必须只走 kvstore 策略: %s", m.ID, raw)
		}
		if !strings.Contains(raw, "model_path") {
			t.Fatalf("%s: 加载参数缺少 model_path（mapping 解析出错？）", m.ID)
		}
	}

	policy := kvcache.DefaultPolicy()
	if policy.RAMMiB <= 0 {
		t.Fatalf("默认策略 ram_mib = %d，会让全局快照关闭", policy.RAMMiB)
	}
	// 原生侧只认这几个键；字段名漂移会让策略静默失效，这里钉住。
	raw, err := policy.JSON()
	if err != nil {
		t.Fatalf("策略序列化失败: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatalf("策略不是合法 JSON: %v", err)
	}
	for _, key := range []string{"ram_mib", "vram_mib", "ssd_mib", "block_mib", "min_capture_tokens",
		"hit_decay_seconds", "watermark_high", "watermark_hard", "persona_pin",
		"ttl_priority2_s", "ttl_priority1_s", "ttl_priority0_s"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("策略缺少字段 %s", key)
		}
	}
}
