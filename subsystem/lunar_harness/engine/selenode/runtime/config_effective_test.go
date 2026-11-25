package runtime

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	hconfig "LunarSubsystem/LunarHarness/engine/selenode/config"
	"LunarSubsystem/LunarHarness/engine/selenode/scheduler"
)

// TestConfigEffective 验证 models.yaml 的设置真的下到了原生层：
// 嵌入归一化、采样默认值（seed/temperature/top_k）、加载参数透传。
func TestConfigEffective(t *testing.T) {
	if os.Getenv("HT_EFFECTIVE") != "1" {
		t.Skip("未设置 HT_EFFECTIVE=1")
	}
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var f hconfig.File
	if err := yaml.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	// 固定种子与温度，才能用"两次输出是否逐字节一致"判断配置是否生效。
	for i := range f.Models {
		if f.Models[i].ID == "light_reasoning" {
			f.Models[i].Sampling.Seed = 12345
			f.Models[i].Sampling.Temperature = 0.3
			f.Models[i].Sampling.TopK = 40
		}
	}
	out, err := yaml.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	tmpYAML := filepath.Join(root, "local_data/bench/models_effective.yaml")
	if err := os.WriteFile(tmpYAML, out, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Init(tmpYAML, filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	// 1) 加载参数里应当出现 sampling / normalize。
	mdl, ok := Model("light_reasoning")
	if !ok {
		t.Fatal("配置里没有 light_reasoning")
	}
	pj, err := scheduler.ParamsJSON(mdl)
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(pj), &params); err != nil {
		t.Fatal(err)
	}
	sampling, _ := params["sampling"].(map[string]any)
	if sampling == nil {
		t.Errorf("ParamsJSON 未携带 sampling: %s", pj)
	} else {
		for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "repeat_penalty", "presence_penalty", "frequency_penalty"} {
			if _, ok := sampling[k]; !ok {
				t.Errorf("sampling 缺少 %s", k)
			}
		}
		if sampling["temperature"] != 0.3 || sampling["top_k"] != float64(40) {
			t.Errorf("sampling 值不对: %v", sampling)
		}
	}
	if params["normalize"] != true {
		t.Errorf("normalize 未透传: %v", params["normalize"])
	}
	// 未写 mmap 时不下发，显式写才出现在参数里。
	if _, ok := params["mmap"]; ok {
		t.Errorf("未配置 mmap 不应该下发: %v", params["mmap"])
	}
	off := false
	withMmap := hconfig.Model{ID: "probe", Kind: hconfig.KindLLM, Model: "probe.gguf", Mmap: &off}
	pjOff, err := scheduler.ParamsJSON(withMmap)
	if err != nil {
		t.Fatal(err)
	}
	var offParams map[string]any
	_ = json.Unmarshal([]byte(pjOff), &offParams)
	if offParams["mmap"] != false {
		t.Errorf("mmap: false 未下发: %s", pjOff)
	}
	t.Logf("加载参数: %s", pj)

	// 2) 嵌入向量应当已做 L2 归一化（范数 = 1）。
	vec, err := Embedding("", "夜色下的城市与灯光")
	if err != nil {
		t.Fatalf("嵌入失败: %v", err)
	}
	var norm2 float64
	for _, v := range vec {
		norm2 += v * v
	}
	norm := math.Sqrt(norm2)
	if math.Abs(norm-1.0) > 1e-3 {
		t.Errorf("嵌入未归一化，L2 范数 = %.4f", norm)
	} else {
		t.Logf("嵌入维度 %d，L2 范数 %.4f", len(vec), norm)
	}

	// 3) 请求不带采样参数时，应回落到配置里的 seed=12345 / temperature=0.3。
	//    两个不同 cache_key 保证上下文独立，输出若一致说明配置生效。
	ask := func(key string) string {
		t.Helper()
		payload := `{"cache_key":"` + key + `","messages":[{"role":"user","content":"用一句话描述秋天"}],"max_tokens":64,"thinking":false}`
		raw, err := Chat("light_reasoning", payload, nil)
		if err != nil {
			t.Fatalf("推理失败: %v", err)
		}
		var r chatResp
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("响应解析失败: %v，原文: %s", err, truncate(raw, 300))
		}
		if r.Text == "" {
			t.Fatalf("响应为空，原文: %s", truncate(raw, 300))
		}
		return r.Text
	}
	a := ask("eff_a")
	b := ask("eff_b")
	if a == "" || b == "" {
		t.Fatalf("响应为空: %q / %q", a, b)
	}
	if a != b {
		t.Errorf("固定 seed 下两次输出不一致，采样默认未生效:\nA=%q\nB=%q", a, b)
	} else {
		t.Logf("固定 seed 输出一致: %q", a)
	}
}
