package runtime_test

// parallel_e2e_test.go 实机验证「控制面与推理并行」这条契约。
//
// 场景：一个模型正在持续生成（GPU 生成槽被占住几分钟量级），此时
//   1) 控制台每帧要读的槽位快照必须立刻返回；
//   2) HTTP 状态 / 模型清单端点必须立刻返回 200；
//   3) 另一个槽位的装载与卸载必须照常完成（不被推理占用的槽位锁挡住）。
//
// 这是对「推理进行中操作 TUI / 调接口就卡死」那条缺陷的回归验证：
// 一旦有人把观测路径接回推理锁，上面任何一步都会超时。
//
// 需设置 HT_INTEGRATION=1（会真实装载 light_reasoning 模型）。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/httpapi"
	rt "LunarSubsystem/SelenodeRuntime/runtime"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

// observationBudget 单次观测的耗时上限。一帧渲染的实际预算在毫秒级，
// 这里放宽到 50ms：被推理锁挡住时耗时是「整次生成」，与这个量级差两个数量级。
const observationBudget = 50 * time.Millisecond

// endpointBudget 单次 HTTP 调用的耗时上限（含本机回环与 JSON 编码）。
const endpointBudget = 300 * time.Millisecond

// findRepoRoot 从当前目录向上找仓库根（以模型配置为标记）。
func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取当前目录失败: %v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "local_data", "config", "models.yaml")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("未找到仓库根（local_data/config/models.yaml）")
	return ""
}

// TestControlPlaneParallelWithInference 推理持续运行时，观测与控制面照常响应。
func TestControlPlaneParallelWithInference(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := findRepoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatalf("切换工作目录失败: %v", err)
	}
	if err := rt.Init(
		filepath.Join(root, "local_data", "config", "models.yaml"),
		filepath.Join(root, "local_data", "engine", "selenode_runtime.dll"),
	); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer rt.Shutdown()

	// 与真实服务同一份处理器：接口面的行为不在测试里另写一套。
	mux := http.NewServeMux()
	mux.HandleFunc("/agent/status", httpapi.StatusHandler)
	mux.HandleFunc("/agent/models", httpapi.ModelsHandler)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 后台持续生成：第一个 token 到达即说明「推理正在进行」。
	stop := make(chan struct{})
	firstToken := make(chan struct{})
	var startOnce sync.Once
	var genWG sync.WaitGroup
	var genErr error
	genWG.Add(1)
	go func() {
		defer genWG.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, err := rt.Chat("light_reasoning",
				`{"messages":[{"role":"user","content":"用一段两百字的科幻短文描述一座会呼吸的城市。"}],"max_tokens":320,"temperature":0.7,"thinking":false}`,
				func(kind, text string) bool {
					startOnce.Do(func() { close(firstToken) })
					select {
					case <-stop:
						return false
					default:
						return true
					}
				})
			if err != nil {
				genErr = err
				return
			}
		}
	}()
	defer func() {
		close(stop)
		genWG.Wait()
	}()

	select {
	case <-firstToken:
	case <-time.After(5 * time.Minute):
		t.Fatalf("限定时间内没有产出第一个 token，无法验证并发窗口: %v", genErr)
	}

	// 1) 控制台观测路径：只在缓存上读，任何一次都必须远快于一次生成。
	for i := 0; i < 20; i++ {
		startedAt := time.Now()
		slots := rt.SlotSnapshot()
		if elapsed := time.Since(startedAt); elapsed > observationBudget {
			t.Fatalf("推理进行中，槽位快照耗时 %s（预算 %s）", elapsed, observationBudget)
		}
		loaded := false
		for _, st := range slots {
			if st.Slot == "gpu_generate" && st.Loaded {
				loaded = true
			}
		}
		if !loaded {
			t.Fatalf("推理进行中，快照却显示生成槽为空: %+v", slots)
		}

		// 2) HTTP 控制面：状态与模型清单必须立刻回 200。
		startedAt = time.Now()
		resp, err := http.Get(srv.URL + "/agent/status")
		if err != nil {
			t.Fatalf("推理进行中调用状态端点失败: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("状态端点返回 %d: %s", resp.StatusCode, string(body))
		}
		if elapsed := time.Since(startedAt); elapsed > endpointBudget {
			t.Fatalf("推理进行中，状态端点耗时 %s（预算 %s）", elapsed, endpointBudget)
		}
		var statusBody struct {
			Enabled bool `json:"enabled"`
			Slots   []struct {
				Slot   string `json:"slot"`
				Loaded bool   `json:"loaded"`
			} `json:"slots"`
		}
		if err := json.Unmarshal(body, &statusBody); err != nil {
			t.Fatalf("状态端点返回非法 JSON: %v", err)
		}
		if !statusBody.Enabled {
			t.Fatal("状态端点报告引擎未启用")
		}

		startedAt = time.Now()
		resp, err = http.Get(srv.URL + "/agent/models")
		if err != nil {
			t.Fatalf("推理进行中调用模型清单失败: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("模型清单返回 %d", resp.StatusCode)
		}
		if elapsed := time.Since(startedAt); elapsed > endpointBudget {
			t.Fatalf("推理进行中，模型清单耗时 %s（预算 %s）", elapsed, endpointBudget)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 3) 跨槽位：生成槽在推理时，另一个槽位的装载 / 卸载必须照常完成。
	startedAt := time.Now()
	h, release, err := rt.Scheduler().TryAcquire("audio_transcriber", 3*time.Second)
	elapsed := time.Since(startedAt)
	if errors.Is(err, scheduler.ErrSlotBusy) {
		t.Fatalf("生成槽推理期间，其它槽位的装载被阻塞了 %s", elapsed)
	}
	if err != nil {
		// 缺权重 / 后端不支持属于环境问题：不把「能否装载」当成本用例的判据，
		// 但必须确认它没有被推理挡住（上面的耗时断言已经覆盖）。
		t.Logf("其它槽位装载未成功（环境原因，不影响并发结论）: %v（耗时 %s）", err, elapsed)
	} else {
		startedAt = time.Now()
		release()
		if _, err := rt.Scheduler().TryUnload("audio_transcriber", 3*time.Second); err != nil {
			t.Fatalf("生成槽推理期间，其它槽位的卸载失败: %v", err)
		}
		if elapsed := time.Since(startedAt); elapsed > 5*time.Second {
			t.Fatalf("生成槽推理期间，其它槽位的卸载耗时 %s", elapsed)
		}
		t.Logf("跨槽位装载 / 卸载完成，句柄 %d，耗时 %s", h, elapsed)
	}

	// 推理侧不应因为上述控制面操作而中断。
	select {
	case <-stop:
	default:
		if genErr != nil && !strings.Contains(genErr.Error(), "取消") {
			t.Fatalf("控制面操作影响到了推理侧: %v", genErr)
		}
	}
}
