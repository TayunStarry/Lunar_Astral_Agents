//go:build windows

package runtime

// moe_bench_test.go 四个 MoE 模型（gemma-4 / qwen-3.6 / ternary-bonsai-2.5 / qwen-4）的逐模型验收：
// 显存与内存占用、五类任务的输出速度与首 token、智能体切换后命中、卸载重载后命中。
//
// 需要真机权重与显存：HT_BENCH_MOE=1。默认跳过（四个模型合计要装载 ≈ 40 GB 权重）。
// 结果同时进 environment/test/tests/selenode/bench/ 的 json 与 md（与 TestSelenodeBench 同一套产物）。

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// ---------- 进程内存（工作集 / 私有字节）----------

type processMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

func processMemory() (workingSetMiB, privateMiB int64) {
	psapi := syscall.NewLazyDLL("psapi.dll")
	proc := psapi.NewProc("GetProcessMemoryInfo")
	if err := proc.Find(); err != nil {
		return -1, -1
	}
	var c processMemoryCounters
	c.cb = uint32(unsafe.Sizeof(c))
	k32 := syscall.NewLazyDLL("kernel32.dll")
	getCurrent, _, _ := k32.NewProc("GetCurrentProcess").Call()
	ok, _, _ := proc.Call(getCurrent, uintptr(unsafe.Pointer(&c)), uintptr(c.cb))
	if ok == 0 {
		return -1, -1
	}
	const mib = 1024 * 1024
	return int64(c.WorkingSetSize) / mib, int64(c.PrivateUsage) / mib
}

type resPoller struct {
	stop     chan struct{}
	done     chan struct{}
	peakWS   atomic.Int64
	peakPriv atomic.Int64
}

func startResPeak() *resPoller {
	p := &resPoller{stop: make(chan struct{}), done: make(chan struct{})}
	if ws, priv := processMemory(); ws >= 0 {
		p.peakWS.Store(ws)
		p.peakPriv.Store(priv)
	}
	go func() {
		defer close(p.done)
		tk := time.NewTicker(200 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-tk.C:
				if ws, priv := processMemory(); ws > p.peakWS.Load() {
					p.peakWS.Store(ws)
					p.peakPriv.Store(priv)
				}
			}
		}
	}()
	return p
}

func (p *resPoller) finish() (int64, int64) {
	close(p.stop)
	<-p.done
	return p.peakWS.Load(), p.peakPriv.Load()
}

// ---------- 素材：一张真的图（给「图片描述」任务）----------

func writeCaptionImage(t *testing.T, path string) string {
	t.Helper()
	const size = 512
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// 夜空到海面的渐变，右下角一轮浅色月盘：内容确定、可复现。
			r := uint8(20 + 22*y/size)
			g := uint8(28 + 30*y/size)
			b := uint8(60 + 70*y/size)
			dx, dy := x-size*3/4, y-size/4
			if dx*dx+dy*dy < 48*48 {
				r, g, b = 236, 232, 208
			}
			img.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("写测试图失败: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
	return filepath.ToSlash(path)
}

// ---------- 任务集 ----------

type benchTask struct {
	name     string
	messages []map[string]any
	maxTok   int
}

func moeTasks(imgPath string) []benchTask {
	summarySrc := strings.Repeat(
		"流域上游的湿地在这十年里恢复了六千公顷，候鸟数量从两万只回升到七万只；"+
			"下游的灌溉区因此把取水量压低了百分之十二，但枯水期的航运仍要限载。"+
			"地方财政把生态补偿金的一半投进了污水管网，另一半用于退耕补贴。", 4)
	return []benchTask{
		{
			name: "写故事",
			messages: []map[string]any{
				{"role": "user", "content": "写一个 180 字左右的短篇故事：雨夜末班车上的陌生人。要有画面感。"},
			}, maxTok: 200,
		},
		{
			name: "写HTML",
			messages: []map[string]any{
				{"role": "user", "content": "写一个完整的单文件 HTML（内联 CSS/JS）：深色主题的番茄钟，25 分钟计时，含开始与暂停按钮。直接输出代码，不要解释。"},
			}, maxTok: 320,
		},
		{
			name: "角色扮演",
			messages: []map[string]any{
				{"role": "system", "content": "你叫月华：冷静、话少、黑发红瞳的少女，说话带一点疏离感，偶尔露出关心。"},
				{"role": "user", "content": "今天有点累。"},
			}, maxTok: 160,
		},
		{
			name: "资料摘要",
			messages: []map[string]any{
				{"role": "user", "content": "用三句话概括下面这段材料的要点：\n" + summarySrc},
			}, maxTok: 160,
		},
		{
			name: "图片描述",
			messages: []map[string]any{
				{"role": "user", "content": []map[string]any{
					{"type": "image_url", "image_url": map[string]any{"url": imgPath}},
					{"type": "text", "text": "描述这张图的画面内容与配色，不超过 80 字。"},
				}},
			}, maxTok: 120,
		},
	}
}

func askOnce(t *testing.T, modelID, cacheKey string, messages []map[string]any, maxTok int) (chatResp, float64) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"cache_key":      cacheKey,
		"cache_priority": 1,
		"messages":       messages,
		"max_tokens":     maxTok,
		"temperature":    0.2,
		"thinking":       false,
	})
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	r, wall, err := chatOnce(modelID, string(payload))
	if err != nil {
		t.Fatalf("%s 请求失败: %v", modelID, err)
	}
	return r, wall
}

// moeModel 一个待测模型：label 是报告里的名字，key 是运行期装载键。
//
// 绑定到用途（mapping）的模型只按用途名装载：qwen-4 绑在 default_reasoning 上，
// 物理 id 不会再出现在可装载名单里（config.ActiveModels 的口径），所以这里用用途名。
type moeModel struct {
	label string
	key   string
}

var moeModels = []moeModel{
	{"gemma-4-12b", "gemma-4-12b"},
	{"qwen-3.6", "qwen-3.6"},
	{"ternary-bonsai-2.5", "ternary-bonsai-2.5"},
	{"qwen-4", "default_reasoning"},
}

// engineCheckpointOnly 标明「前缀复用由引擎按自己的检查点粒度决定」的通道：
// qwen-3.6（q36 混合 GDN）在会话内每 4096 token 落一个检查点，短于该粒度的会话
// 恢复不了（engine 侧 resume_len 返回 0），这不是 kvstore 的快照缺失。
func engineCheckpointOnly(label string) bool { return label == "qwen-3.6" }

func TestMoEBench(t *testing.T) {
	if os.Getenv("HT_BENCH_MOE") != "1" {
		t.Skip("未设置 HT_BENCH_MOE=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	benchLogf = t.Logf
	outDir := filepath.Join(root, "environment/test/tests/selenode/bench")
	_ = os.MkdirAll(outDir, 0o755)
	imgPath := writeCaptionImage(t, filepath.Join(outDir, "caption_input.png"))

	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	idleVRAM := vramUsedMiB()
	idleWS, idlePriv := processMemory()
	rec("moe_env", "idle", "vram", float64(idleVRAM), "MiB", "引擎初始化后空载")
	rec("moe_env", "idle", "working_set", float64(idleWS), "MiB", "进程工作集")
	rec("moe_env", "idle", "private", float64(idlePriv), "MiB", "进程私有字节")

	// 每次运行一套新的 cache_key：仓库跨进程有效，固定键会让「首轮」直接命中上一轮的条目，
	// 冷启动的数字就看不出来了。卸载重载仍在同一次运行内用同一个键，测的正是跨装载恢复。
	stamp := fmt.Sprintf("%d", time.Now().Unix())

	for _, m := range moeModels {
		m := m
		modelID := m.label
		t.Run(modelID, func(t *testing.T) {
			unloadAll()
			time.Sleep(700 * time.Millisecond)

			peak := startVRAMPeak()
			res := startResPeak()
			loadMs, loadDelta := loadTimed(t, m.key)
			time.Sleep(500 * time.Millisecond)
			afterVRAM := vramUsedMiB()
			afterWS, afterPriv := processMemory()
			rec(modelID, "load", "load_ms", loadMs, "ms", "权重 + KV 分配（装载键 "+m.key+"）")
			rec(modelID, "load", "vram_after", float64(afterVRAM), "MiB", fmt.Sprintf("空载 %d，增量 %d（采样 %d）", idleVRAM, afterVRAM-idleVRAM, loadDelta))
			rec(modelID, "load", "working_set_after", float64(afterWS), "MiB", fmt.Sprintf("空载 %d，增量 %d", idleWS, afterWS-idleWS))
			rec(modelID, "load", "private_after", float64(afterPriv), "MiB", "")

			var cachedSum, promptSum int
			for _, task := range moeTasks(imgPath) {
				key := "moe_" + stamp + "_" + modelID + "_" + task.name
				r, wall := askOnce(t, m.key, key, task.messages, task.maxTok)
				rec(modelID, task.name, "tps", tps(r, wall), "tok/s",
					fmt.Sprintf("tokens=%d prompt=%d cached=%d stop=%s", r.Tokens, r.Prompt, r.Cached, r.Stop))
				rec(modelID, task.name, "ttft_ms", r.Prefill+r.First, "ms",
					fmt.Sprintf("prefill=%.0fms + 首 token %.1fms", r.Prefill, r.First))
				rec(modelID, task.name, "prefill_ms", r.Prefill, "ms", "")
				rec(modelID, task.name, "e2e_ms", wall, "ms", "")
				if r.Tokens == 0 {
					t.Logf("%s / %s 没有产出 token（stop=%s）", modelID, task.name, r.Stop)
				}
				cachedSum += r.Cached
				promptSum += r.Prompt
			}
			rec(modelID, "tasks", "cached_pct", pct(cachedSum, promptSum), "%",
				fmt.Sprintf("五类任务合计 %d/%d（各自独立 cache_key，应为 0）", cachedSum, promptSum))

			// ----- 长前缀复用：同一段 ≈4.3k token 的提示词问两遍 -----
			// 说明引擎侧的自有检查点粒度：qwen-3.6 每 4096 token 一个，短会话恢复不了，
			// 这里用超过该粒度的提示词验证「到了检查点就能复用」。
			filler := strings.Repeat("编号条目：这一段用于把提示词推到四千 token 以上，内容本身没有意义。", 130)
			longMsgs := []map[string]any{{"role": "user", "content": "下面是一串编号条目，只回复最后一个编号。\n" + filler}}
			longKey := "moe_" + stamp + "_" + modelID + "_long"
			l1, _ := askOnce(t, m.key, longKey, longMsgs, 8)
			l2, _ := askOnce(t, m.key, longKey, longMsgs, 8)
			rec(modelID, "长前缀复用", "cached_pct", pct(l2.Cached, l2.Prompt), "%",
				fmt.Sprintf("首轮 %d/%d（prefill %.0fms）→ 次轮 %d/%d（prefill %.0fms）",
					l1.Cached, l1.Prompt, l1.Prefill, l2.Cached, l2.Prompt, l2.Prefill))

			// ----- 智能体切换：同一段长 system，A → B → A -----
			sys := "你是一个严谨的测试助手。以下是长期稳定的规则说明，必须遵守：" +
				strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 70)
			userA := []map[string]any{{"role": "system", "content": sys}, {"role": "user", "content": "只回复数字 1"}}
			userB := []map[string]any{{"role": "system", "content": strings.Replace(sys, "回答保持简洁", "只输出数字", 1)}, {"role": "user", "content": "只回复数字 2"}}
			a1, _ := askOnce(t, m.key, "moe_"+stamp+"_"+modelID+"_agentA", userA, 8)
			b1, _ := askOnce(t, m.key, "moe_"+stamp+"_"+modelID+"_agentB", userB, 8)
			a2, _ := askOnce(t, m.key, "moe_"+stamp+"_"+modelID+"_agentA", userA, 8)
			rec(modelID, "切回智能体", "cached_pct", pct(a2.Cached, a2.Prompt), "%",
				fmt.Sprintf("A %d/%d → B %d/%d → A %d/%d", a1.Cached, a1.Prompt, b1.Cached, b1.Prompt, a2.Cached, a2.Prompt))
			rec(modelID, "切回智能体", "prefill_ms", a2.Prefill, "ms", fmt.Sprintf("首轮 %.0fms", a1.Prefill))
			switch {
			case a2.Cached > 0:
			case engineCheckpointOnly(modelID):
				t.Logf("%s 切回智能体后 0 命中：该通道前缀复用由引擎按检查点粒度决定（短会话 < 4096 token 无可挂检查点）", modelID)
			default:
				t.Errorf("%s 切回智能体后未命中快照：%d/%d", modelID, a2.Cached, a2.Prompt)
			}

			// ----- 会话增长：同一个 cache_key，提示词逐轮加长（真实多轮对话的形状）-----
			// 每轮都要写一份新的边界快照，这里要的是「前缀不变、只追加」：cached 应逐轮跟到上一轮的长度，
			// 仓库侧只应多出最后一段量化块（导出体积的日志在 stderr）。
			growKey := "moe_" + stamp + "_" + modelID + "_grow"
			var growTrace []string
			var growLast chatResp
			hist := []map[string]any{{"role": "system", "content": sys}}
			for i := 0; i < 3; i++ {
				hist = append(hist, map[string]any{"role": "user", "content": "请只回复 OK。第 " + fmt.Sprint(i+1) +
					" 轮补充：" + strings.Repeat("补充说明：这条配置保持不变，只用于把对话推长一点。", 4*(i+1))})
				r, _ := askOnce(t, m.key, growKey, hist, 8)
				growTrace = append(growTrace, fmt.Sprintf("%d/%d（prefill %.0fms）", r.Cached, r.Prompt, r.Prefill))
				growLast = r
				// 下一轮把这一轮的回复带回历史：真实对话就是这样长起来的。
				hist = append(hist, map[string]any{"role": "assistant", "content": "OK"})
			}
			rec(modelID, "会话增长", "cached_pct", pct(growLast.Cached, growLast.Prompt), "%",
				"同键三轮逐轮加长："+strings.Join(growTrace, " → "))

			// ----- 卸载后重载：同一 cache_key 的快照应跨装载存活 -----
			unloadMs, freed := unloadTimed(t, m.key)
			rec(modelID, "卸载重载", "unload_ms", unloadMs, "ms", "")
			rec(modelID, "卸载重载", "vram_freed", float64(freed), "MiB", "")
			reloadMs, _ := loadTimed(t, m.key)
			rec(modelID, "卸载重载", "reload_ms", reloadMs, "ms", "含权重重新装载")
			a3, _ := askOnce(t, m.key, "moe_"+stamp+"_"+modelID+"_agentA", userA, 8)
			rec(modelID, "卸载重载", "cached_pct", pct(a3.Cached, a3.Prompt), "%",
				fmt.Sprintf("重载后 %d/%d，prefill %.0fms", a3.Cached, a3.Prompt, a3.Prefill))
			switch {
			case a3.Cached > 0:
			case engineCheckpointOnly(modelID):
				t.Logf("%s 重载后 0 命中：同前，引擎检查点粒度不支持短会话恢复", modelID)
			default:
				t.Errorf("%s 卸载重载后未恢复快照：%d/%d", modelID, a3.Cached, a3.Prompt)
			}

			peakVRAM := peak.finish()
			peakWS, peakPriv := res.finish()
			rec(modelID, "占用", "vram_peak", float64(peakVRAM), "MiB", "整段测试峰值")
			rec(modelID, "占用", "working_set_peak", float64(peakWS), "MiB", "")
			rec(modelID, "占用", "private_peak", float64(peakPriv), "MiB", "")

			unloadTimed(t, m.key)
		})
	}

	writeBenchArtifacts(t, outDir)
}
