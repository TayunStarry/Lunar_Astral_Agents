package runtime

import (
	"encoding/json"
	"path/filepath"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

// TestKVParamsReachNative 盯住「配置 → 原生加载参数」这条链路。
//
// 排查 KV 不命中时最容易走偏的一环就是这里：yaml 里写了 kv_prefix_cache_mb，
// 但 ParamsJSON 没下发、或下发了 0，原生侧 snapshots_.enabled() 就是 false，
// 于是同标识复用、跨标识切回、跨模型回归全部退化成全量重算。
// 这条测试不装载任何模型，只校验参数契约，秒级完成。
func TestKVParamsReachNative(t *testing.T) {
	root := repoRoot(t)
	file, err := hconfig.Load(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Skipf("跳过：读不到模型配置（%v）", err)
	}
	byRole := make(map[string]hconfig.Model, len(file.Models))
	for _, m := range file.ActiveModels() {
		byRole[m.ID] = m
	}

	for _, id := range kvCacheAssertedModels {
		m, ok := byRole[id]
		if !ok {
			t.Fatalf("%s 不在 mapping 里，但基准与联调用例断言它命中 cached", id)
		}
		raw, err := scheduler.ParamsJSON(m)
		if err != nil {
			t.Fatalf("%s: 生成加载参数失败: %v", id, err)
		}
		var params struct {
			KVPrefixCacheMB *int     `json:"kv_prefix_cache_mb"`
			HotAgents       []string `json:"kv_cache_hot_agents"`
			Model           string   `json:"model_path"`
			Backend         string   `json:"backend"`
		}
		if err := json.Unmarshal([]byte(raw), &params); err != nil {
			t.Fatalf("%s: 加载参数不是 JSON: %v", id, err)
		}
		if params.KVPrefixCacheMB == nil {
			t.Fatalf("%s: 加载参数缺少 kv_prefix_cache_mb（原生侧会按 0 处理并关闭快照）", id)
		}
		if *params.KVPrefixCacheMB <= 0 {
			t.Fatalf("%s: kv_prefix_cache_mb = %d，快照被关闭", id, *params.KVPrefixCacheMB)
		}
		if params.Model == "" {
			t.Fatalf("%s: 加载参数缺少 model_path（mapping 解析出错？）", id)
		}
		t.Logf("%s: kv_prefix_cache_mb=%d 热点名单=%d 条 backend=%s",
			id, *params.KVPrefixCacheMB, len(params.HotAgents), params.Backend)
	}
}
