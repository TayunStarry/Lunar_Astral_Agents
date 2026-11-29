//go:build windows

package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestSelenodeBenchIdleUnload 验证空闲自动卸载：把 idle_unload_seconds 压到 5 秒，
// 观察空闲扫描是否真正卸载权重并释放显存，以及重新装载后上下文快照是否仍在。
func TestSelenodeBenchIdleUnload(t *testing.T) {
	if os.Getenv("HT_IDLE") != "1" {
		t.Skip("未设置 HT_IDLE=1")
	}
	root, _ := filepath.Abs("../../../../..")
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(root, "local_data/bench")
	_ = os.MkdirAll(outDir, 0o755)

	raw, err := os.ReadFile(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`idle_unload_seconds:\s*\d+`)
	yaml := re.ReplaceAllString(string(raw), "idle_unload_seconds: 5")
	idlePath := filepath.Join(outDir, "models_idle.yaml")
	if err := os.WriteFile(idlePath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Init(idlePath, filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	benchLogf = t.Logf
	base := vramUsedMiB()
	rec("env", "gpu", "idle_vram", float64(base), "MiB", "空闲卸载试验")

	_, rel, err := Scheduler().Acquire("primary_reasoning")
	if err != nil {
		t.Fatalf("加载主模型失败: %v", err)
	}
	rel()
	time.Sleep(700 * time.Millisecond)
	loadedVRAM := vramUsedMiB()
	rec("auto_unload", "primary_reasoning", "vram_loaded", float64(loadedVRAM), "MiB", "空闲卸载前的常驻显存")

	// 空闲扫描 30 秒一轮；idle 阈值 5 秒，最迟约 35 秒后应卸载。
	waitGpuUnloaded := func(t *testing.T, limit time.Duration) bool {
		t.Helper()
		deadline := time.Now().Add(limit)
		for time.Now().Before(deadline) {
			time.Sleep(2 * time.Second)
			for _, st := range Scheduler().Status() {
				if st.Slot == "gpu_generate" && !st.Loaded {
					return true
				}
			}
		}
		return false
	}
	if !waitGpuUnloaded(t, 70*time.Second) {
		t.Fatal("超过 70 秒仍未自动卸载")
	}
	rec("auto_unload", "primary_reasoning", "auto_unloaded", 1, "bool", "空闲扫描自动卸载成功")

	time.Sleep(700 * time.Millisecond)
	after := vramUsedMiB()
	rec("auto_unload", "primary_reasoning", "vram_after_auto", float64(after), "MiB", fmt.Sprintf("释放 %d", loadedVRAM-after))

	// 重新装载：上下文快照应寄存并恢复。
	sys := "你是空闲卸载后的回归测试助手：" + strings.Repeat("规则条目：回答保持简洁。", 80)
	payload, _ := json.Marshal(map[string]any{
		"cache_key":      "idle_reload",
		"cache_priority": 1,
		"messages": []map[string]string{
			{"role": "system", "content": sys},
			{"role": "user", "content": "只回复数字 9"},
		},
		"max_tokens": 8, "temperature": 0.2, "thinking": false,
	})
	r1, _, err := chatOnce("primary_reasoning", string(payload))
	if err != nil {
		t.Fatalf("重新装载后推理失败: %v", err)
	}
	rec("auto_unload", "primary_reasoning", "reload_prefill_ms", r1.Prefill, "ms", "重新装载后的首次请求")

	// 再次空闲卸载，然后回归：这一轮应能命中寄存的快照。
	if !waitGpuUnloaded(t, 70*time.Second) {
		t.Fatal("第二次空闲卸载未发生")
	}
	_, rel2, err := Scheduler().Acquire("primary_reasoning")
	if err != nil {
		t.Fatalf("第二次重新装载失败: %v", err)
	}
	rel2()
	r2, _, err := chatOnce("primary_reasoning", string(payload))
	if err != nil {
		t.Fatalf("第二次推理失败: %v", err)
	}
	rec("auto_unload", "primary_reasoning", "reload_cached_pct", pct(r2.Cached, r2.Prompt), "%", fmt.Sprintf("%d/%d", r2.Cached, r2.Prompt))
	if r2.Cached <= 0 {
		t.Errorf("空闲卸载后回归未恢复 KV 快照: %d/%d", r2.Cached, r2.Prompt)
	}

	writeBenchArtifacts(t, outDir)
}
