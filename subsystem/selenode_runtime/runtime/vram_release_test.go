package runtime_test

// vram_release_test.go 显存安全措施的回归用例：卸载后显存必须真的归还，
// 且 BackendInfo() 必须是实时读数（曾因返回 Init 时的快照而恒为同一个数字）。
//
// 只在接上真实原生库时运行：HT_INTEGRATION=1。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/runtime"
)

// backendFreeMiB 通过公开 API 读一次显存（走 ht_backend_info 实时查询）。
func backendFreeMiB(t *testing.T, tag string) (free, total int, raw string) {
	t.Helper()
	raw = runtime.BackendInfo()
	if raw == "" {
		t.Fatalf("%s：BackendInfo 为空（原生库未探测到设备）", tag)
	}
	var info struct {
		CUDA struct {
			Devices []struct {
				FreeMiB int `json:"memory_free_mib"`
				TotMiB  int `json:"memory_total_mib"`
			} `json:"devices"`
		} `json:"cuda"`
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatalf("%s：解析失败: %v raw=%s", tag, err, raw)
	}
	if len(info.CUDA.Devices) == 0 {
		t.Fatalf("%s：无 CUDA 设备: %s", tag, raw)
	}
	d := info.CUDA.Devices[0]
	return d.FreeMiB, d.TotMiB, raw
}

// TestVRAMReturnedAfterUnload 装载→卸载一圈后，空闲显存回到基线；过程中读数是活的。
func TestVRAMReturnedAfterUnload(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := findRepoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	defer runtime.Shutdown()
	// 选定后端是进程内固定值，摘要必须与实时信息一致（否则展示与实测会分叉）。
	if runtime.BackendSummary() == "" {
		t.Fatal("BackendSummary 为空：启动时的后端探测没有落下来")
	}

	base, total, _ := backendFreeMiB(t, "启动后（未装载）")

	_, release, err := runtime.Scheduler().Acquire("default_reasoning")
	if err != nil {
		t.Fatalf("装载 default_reasoning 失败: %v", err)
	}
	release()
	loaded, _, _ := backendFreeMiB(t, "装载 default_reasoning 后")
	if loaded >= base {
		t.Fatalf("装载后空闲显存没有下降（%d → %d MiB）：读数不是实时值", base, loaded)
	}
	t.Logf("装载后占用 %d MiB（空闲 %d / 总 %d MiB）", base-loaded, loaded, total)

	if _, err := runtime.Scheduler().Unload("default_reasoning"); err != nil {
		t.Fatalf("卸载失败: %v", err)
	}

	// 卸载是同步归还：最多给 3s 观察，任何时刻都不该停在「没还」的状态。
	start := time.Now()
	var final int
	for time.Since(start) < 3*time.Second {
		final, _, _ = backendFreeMiB(t, "卸载后 +"+time.Since(start).Round(10*time.Millisecond).String())
		if final >= base-64 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if final < base-64 {
		t.Fatalf("显存没有归还：基线空闲 %d MiB，卸载 3s 后仍为 %d MiB", base, final)
	}

	after, _, _ := backendFreeMiB(t, "最终")
	t.Logf("显存已归还：%d → 装载后 %d → 卸载后 %d MiB（基线 %d，总 %d）", base, loaded, after, base, total)
}
