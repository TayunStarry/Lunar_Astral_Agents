//go:build windows

package runtime

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- 结果收集 ----------

type benchRow struct {
	Group  string  `json:"group"`
	Item   string  `json:"item"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit"`
	Note   string  `json:"note"`
}

var benchRows []benchRow

func rec(group, item, metric string, value float64, unit, note string) {
	benchRows = append(benchRows, benchRow{group, item, metric, value, unit, note})
	benchLogf("[%s] %s / %s = %.2f %s  %s", group, item, metric, value, unit, note)
}

var benchLogf = func(string, ...any) {}

func pct(a, b int) float64 {
	if b <= 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}

// ---------- 显存采样 ----------

func vramUsedMiB() int64 {
	out, err := exec.Command("nvidia-smi", "--query-gpu=memory.used", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return -1
	}
	line := strings.Split(strings.TrimSpace(string(out)), "\n")[0]
	v, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
	if err != nil {
		return -1
	}
	return v
}

type vramPoller struct {
	stop chan struct{}
	peak atomic.Int64
	done chan struct{}
}

func startVRAMPeak() *vramPoller {
	p := &vramPoller{stop: make(chan struct{}), done: make(chan struct{})}
	base := vramUsedMiB()
	p.peak.Store(base)
	go func() {
		defer close(p.done)
		tk := time.NewTicker(150 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-tk.C:
				if v := vramUsedMiB(); v > p.peak.Load() {
					p.peak.Store(v)
				}
			}
		}
	}()
	return p
}

func (p *vramPoller) finish() int64 {
	close(p.stop)
	<-p.done
	return p.peak.Load()
}

// ---------- 推理响应 ----------

type chatResp struct {
	Text     string  `json:"text"`
	Prompt   int     `json:"prompt_tokens"`
	Cached   int     `json:"cached_tokens"`
	Tokens   int     `json:"tokens"`
	Prefill  float64 `json:"prefill_ms"`
	First    float64 `json:"first_token_ms"`
	Gen      float64 `json:"gen_ms"`
	Accepted int     `json:"draft_accepted"`
	Proposed int     `json:"draft_proposed"`
	Stop     string  `json:"stop"`
}

func chatOnce(modelID, payload string) (chatResp, float64, error) {
	start := time.Now()
	raw, err := Chat(modelID, payload, nil)
	wall := float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		return chatResp{}, wall, err
	}
	var r chatResp
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return chatResp{}, wall, fmt.Errorf("解析对话结果失败: %w (%s)", err, truncate(raw, 200))
	}
	return r, wall, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func tps(r chatResp, wallMs float64) float64 {
	ms := r.Gen
	if ms <= 0 {
		ms = wallMs
	}
	if r.Tokens <= 0 || ms <= 0 {
		return 0
	}
	return float64(r.Tokens) * 1000 / ms
}

// ---------- 模型装载/卸载计时 ----------

func loadTimed(t *testing.T, modelID string) (ms float64, deltaMiB int64) {
	t.Helper()
	s := Scheduler()
	if s == nil {
		t.Fatal("调度器未初始化")
	}
	before := vramUsedMiB()
	start := time.Now()
	_, release, err := s.Acquire(modelID)
	if err != nil {
		t.Fatalf("加载 %s 失败: %v", modelID, err)
	}
	ms = float64(time.Since(start).Microseconds()) / 1000
	release()
	time.Sleep(700 * time.Millisecond)
	after := vramUsedMiB()
	delta := int64(-1)
	if before >= 0 && after >= 0 {
		delta = after - before
	}
	return ms, delta
}

func unloadTimed(t *testing.T, modelID string) (ms float64, freedMiB int64) {
	t.Helper()
	before := vramUsedMiB()
	start := time.Now()
	ok, err := Scheduler().Unload(modelID)
	if err != nil {
		t.Fatalf("卸载 %s 失败: %v", modelID, err)
	}
	ms = float64(time.Since(start).Microseconds()) / 1000
	time.Sleep(700 * time.Millisecond)
	after := vramUsedMiB()
	freed := int64(-1)
	if before >= 0 && after >= 0 {
		freed = before - after
	}
	if !ok {
		t.Logf("卸载 %s：模型本来未装载", modelID)
	}
	return ms, freed
}

func unloadAll() {
	for _, slot := range []string{"gpu_generate", "cpu_embed", "cpu_asr", "tts"} {
		_, _ = Scheduler().UnloadSlot(slot)
	}
}

// ---------- 素材 ----------

func wavDurationSec(b []byte) float64 {
	if len(b) < 44 {
		return 0
	}
	byteRate := binary.LittleEndian.Uint32(b[28:32])
	if byteRate == 0 {
		return 0
	}
	return float64(len(b)-44) / float64(byteRate)
}

func pickRefWAV(root string) ([]byte, string, error) {
	cands := []string{
		filepath.Join(root, ".scratch/tests/selenode/tts_samples/clone_verify.wav"),
		filepath.Join(root, ".scratch/tests/selenode/tts_samples/split_clone_again.wav"),
	}
	for _, p := range cands {
		if b, err := os.ReadFile(p); err == nil && len(b) > 1024 {
			return b, p, nil
		}
	}
	matches, _ := filepath.Glob(filepath.Join(root, "local_data/multimedia/*.wav"))
	sort.Strings(matches)
	if len(matches) > 0 {
		if b, err := os.ReadFile(matches[0]); err == nil {
			return b, matches[0], nil
		}
	}
	return nil, "", fmt.Errorf("未找到参考音频")
}

func TestSelenodeBench(t *testing.T) {
	if os.Getenv("HT_BENCH") != "1" {
		t.Skip("未设置 HT_BENCH=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	benchLogf = t.Logf
	outDir := filepath.Join(root, ".scratch/tests/selenode/bench")
	_ = os.MkdirAll(outDir, 0o755)

	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	baseVRAM := vramUsedMiB()
	rec("env", "gpu", "idle_vram", float64(baseVRAM), "MiB", "引擎初始化后的空载显存")

	refWAV, refPath, err := pickRefWAV(root)
	if err != nil {
		t.Fatalf("参考音频不可用: %v", err)
	}
	refDur := wavDurationSec(refWAV)
	refText := ""

	// ===== 1. 文本嵌入 =====
	t.Run("embedding", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "text_embedding")
		rec("embedding", "text_embedding", "load_ms", loadMs, "ms", "CPU 槽")
		rec("embedding", "text_embedding", "vram_delta", float64(delta), "MiB", "CPU 模型，显存增量为 0")

		short := "月光穿过云层落在海面。"
		start := time.Now()
		vec, err := Embedding("", short)
		shortMs := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Fatalf("短文本嵌入失败: %v", err)
		}
		if len(vec) != 1024 {
			t.Fatalf("嵌入维度 = %d, want 1024", len(vec))
		}
		rec("embedding", "text_embedding", "encode_short_ms", shortMs, "ms", fmt.Sprintf("%d 字", len([]rune(short))))

		long := strings.Repeat("月光穿过云层落在海面，远处灯塔缓慢旋转。", 130)
		start = time.Now()
		if _, err := Embedding("", long); err != nil {
			t.Fatalf("长文本嵌入失败: %v", err)
		}
		longMs := float64(time.Since(start).Microseconds()) / 1000
		rec("embedding", "text_embedding", "encode_long_ms", longMs, "ms", fmt.Sprintf("%d 字（约 %d token）", len([]rune(long)), 130*12))

		unloadMs, freed := unloadTimed(t, "text_embedding")
		rec("embedding", "text_embedding", "unload_ms", unloadMs, "ms", "CPU 模型")
		rec("embedding", "text_embedding", "free_mib", float64(freed), "MiB", "")
	})

	// ===== 2. 语音转写 =====
	t.Run("asr", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "audio_transcriber")
		rec("asr", "audio_transcriber", "load_ms", loadMs, "ms", "CPU 槽")
		rec("asr", "audio_transcriber", "vram_delta", float64(delta), "MiB", "CPU 模型")

		b64 := base64.StdEncoding.EncodeToString(refWAV)
		start := time.Now()
		text, err := Transcribe("", b64, "wav")
		ms := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Fatalf("转写失败: %v", err)
		}
		refText = strings.TrimSpace(text)
		rec("asr", "audio_transcriber", "transcribe_ms", ms, "ms", fmt.Sprintf("音频 %.2fs，RTF=%.3f", refDur, ms/1000/refDur))
		rec("asr", "audio_transcriber", "rtf", ms/1000/refDur, "x", "实时率（越高越慢）")
		rec("asr", "audio_transcriber", "ref_audio_sec", refDur, "s", filepath.Base(refPath))
		if refText == "" {
			t.Logf("转写结果为空，GPT-SoVITS 的 ref_text 将留空")
		}
	})

	// ===== 3. 轻量推理 =====
	t.Run("light_reasoning", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "light_reasoning")
		rec("llm", "light_reasoning", "load_ms", loadMs, "ms", "0.6B Q4_K_XL")
		rec("llm", "light_reasoning", "vram_delta", float64(delta), "MiB", "含 KV ctx=32768")

		cold := `{"cache_key":"bench_light_cold","messages":[{"role":"user","content":"请连续输出关于人工智能发展史的文字，不要停"}],"max_tokens":128,"temperature":0.2,"thinking":false}`
		warm := `{"cache_key":"bench_light_warm","messages":[{"role":"user","content":"请连续输出关于海洋潮汐原理的文字，不要停"}],"max_tokens":128,"temperature":0.2,"thinking":false}`

		r, wall, err := chatOnce("light_reasoning", cold)
		if err != nil {
			t.Fatalf("冷启动推理失败: %v", err)
		}
		rec("llm", "light_reasoning", "cold_tps", tps(r, wall), "tok/s", fmt.Sprintf("首轮 ttft=%.0fms prefill=%.0fms", r.First, r.Prefill))

		r2, wall2, err := chatOnce("light_reasoning", warm)
		if err != nil {
			t.Fatalf("二次推理失败: %v", err)
		}
		rec("llm", "light_reasoning", "warm_tps", tps(r2, wall2), "tok/s", fmt.Sprintf("ttft=%.0fms prefill=%.0fms", r2.First, r2.Prefill))

		unloadMs, freed := unloadTimed(t, "light_reasoning")
		rec("llm", "light_reasoning", "unload_ms", unloadMs, "ms", "释放权重")
		rec("llm", "light_reasoning", "free_mib", float64(freed), "MiB", "卸载后显存回落")
	})

	// ===== 4. 主模型 =====
	t.Run("primary_reasoning", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "primary_reasoning")
		rec("llm", "primary_reasoning", "load_ms", loadMs, "ms", "12B Q4_K_XL + MTP draft + mmproj")
		rec("llm", "primary_reasoning", "vram_delta", float64(delta), "MiB", "ctx=20480, kv=q8_0, kv_prefix_cache=4096MiB")

		peak := startVRAMPeak()
		cold := `{"cache_key":"bench_primary_cold","messages":[{"role":"user","content":"请写一段介绍月亮与潮汐关系的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`
		r, wall, err := chatOnce("primary_reasoning", cold)
		if err != nil {
			t.Fatalf("主模型冷启动推理失败: %v", err)
		}
		rec("llm", "primary_reasoning", "cold_ttft_ms", wall, "ms", fmt.Sprintf("含首 token；原生 first_token_ms=%.0f", r.First))
		rec("llm", "primary_reasoning", "cold_tps", tps(r, wall), "tok/s", fmt.Sprintf("prefill=%.0fms prompt=%d", r.Prefill, r.Prompt))
		rec("llm", "primary_reasoning", "spec_accept_pct", pct(r.Accepted, r.Proposed), "%", fmt.Sprintf("MTP 接受 %d/%d", r.Accepted, r.Proposed))

		warm := `{"cache_key":"bench_primary_warm","messages":[{"role":"user","content":"请写一段介绍极光成因的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`
		r2, wall2, err := chatOnce("primary_reasoning", warm)
		if err != nil {
			t.Fatalf("主模型二次推理失败: %v", err)
		}
		rec("llm", "primary_reasoning", "warm_ttft_ms", r2.First, "ms", "原生首 token 时间")
		rec("llm", "primary_reasoning", "warm_tps", tps(r2, wall2), "tok/s", fmt.Sprintf("prefill=%.0fms（不同前缀，未命中）", r2.Prefill))
		rec("llm", "primary_reasoning", "peak_vram", float64(peak.finish()), "MiB", "推理过程峰值")
	})

	// ===== 4b. 冷 prefill 与首 token（三模型同一口径）=====
	t.Run("cold_prefill", func(t *testing.T) {
		// 约 1.1k token 的稳定前缀：首次请求不命中任何快照，衡量纯 prefill 与首 token 延迟。
		long := strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 110)
		for _, id := range []string{"light_reasoning", "primary_reasoning", "ternary-bonsai-2.5-27b"} {
			loadMs, delta := loadTimed(t, id)
			rec("llm", id, "cold_load_ms", loadMs, "ms", "冷启动装载权重")
			rec("llm", id, "cold_load_vram", float64(delta), "MiB", "装载后显存增量")

			key := "bench_coldprefill_" + id
			ask := func(user string) (chatResp, float64, error) {
				payload, _ := json.Marshal(map[string]any{
					"cache_key":      key,
					"cache_priority": 1,
					"messages": []map[string]string{
						{"role": "system", "content": long},
						{"role": "user", "content": user},
					},
					"max_tokens": 8, "temperature": 0.2, "thinking": false,
				})
				return chatOnce(id, string(payload))
			}

			r, wall, err := ask("只回答一个字。")
			if err != nil {
				t.Fatalf("%s 冷 prefill 失败: %v", id, err)
			}
			rec("llm", id, "cold_prefill_ms", r.Prefill, "ms", fmt.Sprintf("prompt=%d，未命中快照", r.Prompt))
			rec("llm", id, "cold_ttft_ms", r.Prefill+r.First, "ms", fmt.Sprintf("prefill %.0f + 首 token %.2f", r.Prefill, r.First))
			rec("llm", id, "cold_e2e_ms", wall, "ms", "含首个请求的端到端")
			rec("llm", id, "spec_accept_pct", pct(r.Accepted, r.Proposed), "%",
				fmt.Sprintf("MTP 接受 %d/%d", r.Accepted, r.Proposed))

			r2, wall2, err := ask("再回答一个字。")
			if err != nil {
				t.Fatalf("%s 命中快照复问失败: %v", id, err)
			}
			rec("llm", id, "warm_prefill_ms", r2.Prefill, "ms", fmt.Sprintf("cached=%d/%d", r2.Cached, r2.Prompt))
			rec("llm", id, "warm_ttft_ms", r2.Prefill+r2.First, "ms", fmt.Sprintf("首 token 端到端 %.0fms", wall2))
			rec("llm", id, "warm_e2e_ms", wall2, "ms", "命中快照的端到端")

			unloadTimed(t, id)
		}
	})

	// ===== 4c. 27B 混合注意力模型 =====
	t.Run("ternary_reasoning", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "ternary-bonsai-2.5-27b")
		rec("llm", "ternary-bonsai-2.5-27b", "load_ms", loadMs, "ms", "27B PTQ1_0 + 内嵌 MTP + mmproj")
		rec("llm", "ternary-bonsai-2.5-27b", "vram_delta", float64(delta), "MiB", "ctx=20480, 混合线性注意力")

		cold := `{"cache_key":"bench_ternary_cold","messages":[{"role":"user","content":"请写一段介绍森林四季的文字，尽量详细"}],"max_tokens":128,"temperature":0.2,"thinking":false}`
		r, wall, err := chatOnce("ternary-bonsai-2.5-27b", cold)
		if err != nil {
			t.Fatalf("27B 冷启动推理失败: %v", err)
		}
		rec("llm", "ternary-bonsai-2.5-27b", "cold_tps", tps(r, wall), "tok/s", fmt.Sprintf("prefill=%.0fms prompt=%d", r.Prefill, r.Prompt))
		rec("llm", "ternary-bonsai-2.5-27b", "spec_accept_pct", pct(r.Accepted, r.Proposed), "%",
			fmt.Sprintf("MTP 接受 %d/%d", r.Accepted, r.Proposed))

		warm := `{"cache_key":"bench_ternary_warm","messages":[{"role":"user","content":"请写一段介绍沙漠昼夜的文字，尽量详细"}],"max_tokens":128,"temperature":0.2,"thinking":false}`
		r2, wall2, err := chatOnce("ternary-bonsai-2.5-27b", warm)
		if err != nil {
			t.Fatalf("27B 二次推理失败: %v", err)
		}
		rec("llm", "ternary-bonsai-2.5-27b", "warm_tps", tps(r2, wall2), "tok/s", fmt.Sprintf("prefill=%.0fms", r2.Prefill))
		unloadTimed(t, "ternary-bonsai-2.5-27b")
	})

	// ===== 5. 跨智能体 KV 复用 =====
	t.Run("kv_agent_switch", func(t *testing.T) {
		sysA := "你是一个严谨的测试助手。以下是长期稳定的规则说明，请务必遵守：" +
			strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
		sysB := "你是另一个测试助手。以下是另一套长期稳定的规则说明：" +
			strings.Repeat("规则条目：只输出数字，不要解释。", 80)
		ask := func(key, system, user string) chatResp {
			t.Helper()
			payload, _ := json.Marshal(map[string]any{
				"cache_key":      key,
				"cache_priority": 1,
				"messages": []map[string]string{
					{"role": "system", "content": system},
					{"role": "user", "content": user},
				},
				"max_tokens": 8, "temperature": 0.2, "thinking": false,
			})
			r, _, err := chatOnce("primary_reasoning", string(payload))
			if err != nil {
				t.Fatalf("对话失败: %v", err)
			}
			return r
		}
		a1 := ask("bench_agent_a", sysA, "只回复数字 1")
		b1 := ask("bench_agent_b", sysB, "只回复数字 2")
		a2 := ask("bench_agent_a", sysA, "只回复数字 1")
		// 同一智能体继续一轮对话：历史整体增长，公共前缀应全部复用。
		multi, _ := json.Marshal(map[string]any{
			"cache_key":      "bench_agent_a",
			"cache_priority": 1,
			"messages": []map[string]string{
				{"role": "system", "content": sysA},
				{"role": "user", "content": "只回复数字 1"},
				{"role": "assistant", "content": "1"},
				{"role": "user", "content": "再加一"},
			},
			"max_tokens": 8, "temperature": 0.2, "thinking": false,
		})
		a3, _, err := chatOnce("primary_reasoning", string(multi))
		if err != nil {
			t.Fatalf("同智能体多轮失败: %v", err)
		}

		rec("kv", "agent_A_first", "cached_pct", pct(a1.Cached, a1.Prompt), "%", fmt.Sprintf("%d/%d", a1.Cached, a1.Prompt))
		rec("kv", "agent_B_first", "cached_pct", pct(b1.Cached, b1.Prompt), "%", fmt.Sprintf("%d/%d", b1.Cached, b1.Prompt))
		rec("kv", "agent_A_return", "cached_pct", pct(a2.Cached, a2.Prompt), "%", fmt.Sprintf("%d/%d", a2.Cached, a2.Prompt))
		rec("kv", "agent_A_prefill_first", "prefill_ms", a1.Prefill, "ms", "")
		rec("kv", "agent_A_prefill_return", "prefill_ms", a2.Prefill, "ms", "命中后应显著降低")
		rec("kv", "agent_A_prefill_speedup", "ratio", a1.Prefill/a2.Prefill, "x", "首轮/回归")
		rec("kv", "agent_A_multiturn", "cached_pct", pct(a3.Cached, a3.Prompt), "%", fmt.Sprintf("%d/%d（同智能体追加一轮）", a3.Cached, a3.Prompt))
		rec("kv", "agent_A_multiturn", "prefill_ms", a3.Prefill, "ms", "")
		if a2.Cached <= 0 {
			t.Errorf("切回智能体后未命中前缀缓存: %d/%d", a2.Cached, a2.Prompt)
		}
	})

	// ===== 6. 跨模型切换后回归 =====
	t.Run("kv_model_switch", func(t *testing.T) {
		sys := "你是跨模型切换的测试助手。以下是长期稳定的规则说明：" +
			strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
		payload, _ := json.Marshal(map[string]any{
			"cache_key":      "bench_kv_model",
			"cache_priority": 1,
			"messages": []map[string]string{
				{"role": "system", "content": sys},
				{"role": "user", "content": "只回复数字 3"},
			},
			"max_tokens": 8, "temperature": 0.2, "thinking": false,
		})
		ask := func() chatResp {
			t.Helper()
			r, _, err := chatOnce("primary_reasoning", string(payload))
			if err != nil {
				t.Fatalf("对话失败: %v", err)
			}
			return r
		}
		before := vramUsedMiB()
		first := ask()

		// 切到同槽位的轻量模型：主模型被卸载，显存应回落。
		_, relLight, err := Scheduler().Acquire("light_reasoning")
		if err != nil {
			t.Fatalf("切换轻量模型失败: %v", err)
		}
		relLight()
		time.Sleep(700 * time.Millisecond)
		switched := vramUsedMiB()
		rec("kv", "model_switch", "vram_after_switch", float64(switched), "MiB", fmt.Sprintf("切换前 %d，释放 %d", before, before-switched))

		// 回到主模型：重新装载 + 恢复上下文快照。
		start := time.Now()
		r2, _, err := func() (chatResp, float64, error) {
			_, rel, e := Scheduler().Acquire("primary_reasoning")
			if e != nil {
				return chatResp{}, 0, e
			}
			rel()
			return chatOnce("primary_reasoning", string(payload))
		}()
		reloadMs := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Fatalf("回归主模型失败: %v", err)
		}
		rec("kv", "model_switch", "reload_ms", reloadMs, "ms", "含重新装载与首次请求")
		rec("kv", "model_switch", "cached_after_return", float64(r2.Cached), "tok", fmt.Sprintf("%d/%d (%.1f%%)", r2.Cached, r2.Prompt, pct(r2.Cached, r2.Prompt)))
		rec("kv", "model_switch", "first_cached", float64(first.Cached), "tok", "初始请求")
		if r2.Cached <= 0 {
			t.Errorf("跨模型回归后未恢复上下文快照: cached=%d/%d", r2.Cached, r2.Prompt)
		}
	})

	// ===== 7. 图像：文生图 / 图生图 / 超分 =====
	t.Run("image", func(t *testing.T) {
		loadMs, delta := loadTimed(t, "image_generation")
		rec("image", "image_generation", "handle_ms", loadMs, "ms", "句柄创建：sd 侧权重懒加载")
		rec("image", "image_generation", "vram_delta_after_handle", float64(delta), "MiB", "max_gib=10, offload_to_cpu")

		// 首张极小图仅用于把扩散模型 / 文本编码器 / VAE 权重全部拉进显存，
		// 记录真实冷启动装载耗时。
		{
			warm, _ := json.Marshal(map[string]any{
				"prompt": "warm up", "width": 64, "height": 64, "steps": 1, "cfg_scale": 1.0, "seed": 1,
			})
			start := time.Now()
			if _, err := GenerateImage("", string(warm), nil); err != nil {
				t.Fatalf("权重预热失败: %v", err)
			}
			rec("image", "image_generation", "weight_load_ms", float64(time.Since(start).Microseconds())/1000, "ms", "首张 64×64@1，含全部权重装载")
			time.Sleep(700 * time.Millisecond)
			used := vramUsedMiB()
			rec("image", "image_generation", "vram_loaded", float64(used), "MiB", "权重全部就位后的常驻显存")
		}

		gen := func(w, h, steps int, init string, prompt string) ([]byte, float64, int64) {
			t.Helper()
			req := map[string]any{
				"prompt": prompt, "negative_prompt": "lowres, blurry, jpeg artifacts",
				"width": w, "height": h, "steps": steps, "cfg_scale": 1.0, "seed": 20261125,
			}
			if init != "" {
				req["init_image"] = init
			}
			b, _ := json.Marshal(req)
			peak := startVRAMPeak()
			start := time.Now()
			raw, err := GenerateImage("", string(b), nil)
			el := float64(time.Since(start).Microseconds()) / 1000
			peakV := peak.finish()
			if err != nil {
				t.Fatalf("出图失败 %dx%d steps=%d: %v", w, h, steps, err)
			}
			var out struct {
				Images []string `json:"images"`
				Width  int      `json:"width"`
				Height int      `json:"height"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Images) == 0 {
				t.Fatalf("出图结果非法: %v", err)
			}
			pngBytes, err := base64.StdEncoding.DecodeString(out.Images[0])
			if err != nil {
				t.Fatalf("解码图片失败: %v", err)
			}
			if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
				t.Fatalf("解码 PNG 失败: %v", err)
			}
			return pngBytes, el, peakV
		}

		// 文生图
		p512, el512, peak512 := gen(512, 512, 40, "", "a silver fox running under the moon, anime style, highly detailed")
		rec("image", "txt2img 512x512@40", "elapsed_ms", el512, "ms", fmt.Sprintf("%.2f s/张，峰值显存 %d MiB", el512/1000, peak512))
		rec("image", "txt2img 512x512@40", "vram_peak", float64(peak512), "MiB", "")
		_ = os.WriteFile(filepath.Join(outDir, "bench_512.png"), p512, 0o644)

		p1024, el1024, peak1024 := gen(1024, 1024, 40, "", "a silver fox running under the moon, anime style, highly detailed")
		rec("image", "txt2img 1024x1024@40", "elapsed_ms", el1024, "ms", fmt.Sprintf("%.2f s/张，峰值 %d MiB", el1024/1000, peak1024))
		rec("image", "txt2img 1024x1024@40", "vram_peak", float64(peak1024), "MiB", "")
		rec("image", "txt2img scale", "ratio_1024_over_512", el1024/el512, "x", "面积×4 的耗时比")
		_ = os.WriteFile(filepath.Join(outDir, "bench_1024.png"), p1024, 0o644)

		// 超分（4x-AnimeSharp）：先在低水位测一次，再在连续出图后的高水位测一次。
		upscaleOnce := func(label string, src []byte, note string) {
			t.Helper()
			b, _ := json.Marshal(map[string]any{"image": base64.StdEncoding.EncodeToString(src)})
			peak := startVRAMPeak()
			start := time.Now()
			raw, err := UpscaleImage("", string(b))
			el := float64(time.Since(start).Microseconds()) / 1000
			peakV := peak.finish()
			if err != nil {
				rec("image", label, "error", 1, "code", err.Error())
				t.Logf("超分 %s 失败: %v", label, err)
				return
			}
			var out struct {
				Images      []string `json:"images"`
				Width       int      `json:"width"`
				Height      int      `json:"height"`
				CPUFallback bool     `json:"cpu_fallback"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Images) == 0 {
				t.Fatalf("超分结果非法: %v", err)
			}
			rec("image", label, "elapsed_ms", el, "ms", fmt.Sprintf("%.2f s，输出 %d×%d，峰值 %d MiB；%s", el/1000, out.Width, out.Height, peakV, note))
			rec("image", label, "vram_peak", float64(peakV), "MiB", "")
			if out.CPUFallback {
				rec("image", label, "cpu_fallback", 1, "bool", "GPU 分配失败，自动退回 CPU")
			}
		}

		upscaleOnce("upscale 512 (低水位)", p512, "tile=128，出图后立即超分")

		// 图生图（reference 编辑通道）
		initB64 := base64.StdEncoding.EncodeToString(p512)
		for _, size := range []int{512, 768, 1024} {
			name := fmt.Sprintf("img2img %dx%d@40", size, size)
			out, el, peak := gen(size, size, 40, initB64, "change the fur color to warm orange, keep the same fox, pose and background")
			rec("image", name, "elapsed_ms", el, "ms", fmt.Sprintf("%.2f s/张，峰值 %d MiB", el/1000, peak))
			rec("image", name, "vram_peak", float64(peak), "MiB", "")
			_ = os.WriteFile(filepath.Join(outDir, fmt.Sprintf("bench_edit_%d.png", size)), out, 0o644)
		}

		// 连续出图后再超分：此时显存被扩散模型与中间缓冲占满，是真实部署中的调用时序。
		upscaleOnce("upscale 512 (高水位)", p512, "连续出图后，tile=128")

		unloadMs, freed := unloadTimed(t, "image_generation")
		rec("image", "image_generation", "unload_ms", unloadMs, "ms", "")
		rec("image", "image_generation", "free_mib", float64(freed), "MiB", "")
	})

	// ===== 9. TTS =====
	t.Run("tts", func(t *testing.T) {
		texts := map[string]string{
			"short": "月光落在海面上。",
			"mid":   "月光穿过云层落在海面上，远处的灯塔缓慢旋转，潮水在礁石之间来回涌动，夜色安静得像一层薄纱。",
			"long":  strings.Repeat("月光穿过云层落在海面上，远处的灯塔缓慢旋转，潮水在礁石之间来回涌动。", 8),
		}
		refB64 := base64.StdEncoding.EncodeToString(refWAV)

		// GPT-SoVITS 的音色克隆必须提供参考文本：单独跑 TTS 子测试时用 ASR 现取。
		if refText == "" {
			if _, rel, err := Scheduler().Acquire("audio_transcriber"); err == nil {
				rel()
			}
			if txt, err := Transcribe("", refB64, "wav"); err == nil {
				refText = strings.TrimSpace(txt)
				t.Logf("参考音频转写: %q", refText)
			}
		}

		runTTS := func(label, modelID string, payload map[string]any, key string) {
			t.Helper()
			b, _ := json.Marshal(payload)
			start := time.Now()
			raw, err := SpeechSynthesize(modelID, string(b))
			el := float64(time.Since(start).Microseconds()) / 1000
			if err != nil {
				t.Logf("TTS %s 合成失败: %v", label, err)
				rec("tts", label, "error", 1, "code", err.Error())
				return
			}
			var out struct {
				NSamples   int `json:"n_samples"`
				SampleRate int `json:"sample_rate"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil || out.NSamples <= 0 {
				t.Logf("TTS %s 结果非法: %v", label, err)
				rec("tts", label, "error", 2, "code", "非法结果")
				return
			}
			dur := float64(out.NSamples) / float64(out.SampleRate)
			rec("tts", label, "synth_ms", el, "ms", fmt.Sprintf("音频 %.2fs, %d 字", dur, len([]rune(key))))
			rec("tts", label, "audio_sec", dur, "s", "")
			rec("tts", label, "rtf", el/1000/dur, "x", "合成耗时/音频时长，<1 为实时")
			rec("tts", label, "audio_x_realtime", dur/(el/1000), "x", "每秒墙钟产出音频秒数")
		}

		// Qwen3-TTS 0.6B（默认音色克隆）
		loadMs, delta := loadTimed(t, "speech_generation")
		rec("tts", "speech_generation", "load_ms", loadMs, "ms", "0.6B Q8_0")
		rec("tts", "speech_generation", "vram_delta", float64(delta), "MiB", "")
		for _, k := range []string{"short", "mid", "long"} {
			runTTS("qwen_clone/"+k, "speech_generation", map[string]any{"text": texts[k], "lang": "zh", "ref_wav_b64": refB64}, texts[k])
		}
		runTTS("qwen_clone/short_hot", "speech_generation", map[string]any{"text": texts["short"], "lang": "zh", "ref_wav_b64": refB64}, texts["short"])
		unloadMs, freed := unloadTimed(t, "speech_generation")
		rec("tts", "speech_generation", "unload_ms", unloadMs, "ms", "")
		rec("tts", "speech_generation", "free_mib", float64(freed), "MiB", "")

		// Qwen3-TTS 1.7B voice design
		loadMs, delta = loadTimed(t, "qwen-tts-3-voicedesign-1.7b")
		rec("tts", "qwen-tts-3-voicedesign-1.7b", "load_ms", loadMs, "ms", "1.7B Q4_K")
		rec("tts", "qwen-tts-3-voicedesign-1.7b", "vram_delta", float64(delta), "MiB", "")
		for _, k := range []string{"short", "mid", "long"} {
			runTTS("qwen_design/"+k, "qwen-tts-3-voicedesign-1.7b", map[string]any{
				"text": texts[k], "lang": "zh", "instruct": "A gentle young woman, soft and warm tone, moderate pace",
			}, texts[k])
		}
		unloadTimed(t, "qwen-tts-3-voicedesign-1.7b")

		// OmniVoice
		loadMs, delta = loadTimed(t, "omnivoice-base")
		rec("tts", "omnivoice-base", "load_ms", loadMs, "ms", "base Q8_0 + codec F32")
		rec("tts", "omnivoice-base", "vram_delta", float64(delta), "MiB", "")
		for _, k := range []string{"short", "mid", "long"} {
			runTTS("omnivoice/"+k, "omnivoice-base", map[string]any{
				"text": texts[k], "lang": "zh", "instruct": "female, young adult, moderate pitch", "postproc": true,
			}, texts[k])
		}
		unloadTimed(t, "omnivoice-base")
	})

	// ===== 10. 联调极限情景 =====
	t.Run("joint", func(t *testing.T) {
		unloadAll()
		time.Sleep(time.Second)
		baseline := vramUsedMiB()

		// 常驻：嵌入(CPU) + ASR(CPU) + TTS(GPU) + 主模型(GPU)
		models := []string{"text_embedding", "audio_transcriber", "speech_generation", "primary_reasoning"}
		for _, id := range models {
			_, rel, err := Scheduler().Acquire(id)
			if err != nil {
				t.Fatalf("联调装载 %s 失败: %v", id, err)
			}
			rel()
		}
		time.Sleep(time.Second)
		jointVRAM := vramUsedMiB()
		rec("joint", "4 models resident", "vram_total", float64(jointVRAM), "MiB", fmt.Sprintf("空载 %d，增量 %d", baseline, jointVRAM-baseline))

		payload := `{"cache_key":"bench_joint_llm","messages":[{"role":"user","content":"请写一段介绍星空的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`
		peak := startVRAMPeak()
		r, wall, err := chatOnce("primary_reasoning", payload)
		if err != nil {
			t.Fatalf("联调下主模型推理失败: %v", err)
		}
		rec("joint", "llm under joint", "tps", tps(r, wall), "tok/s", fmt.Sprintf("prefill=%.0fms ttft=%.0fms", r.Prefill, r.First))
		rec("joint", "llm under joint", "peak_vram", float64(peak.finish()), "MiB", "")

		// 反复解码，模拟对话期间再请求一次
		r2, wall2, err := chatOnce("primary_reasoning", strings.Replace(payload, "bench_joint_llm", "bench_joint_llm2", 1))
		if err != nil {
			t.Fatalf("联调下主模型二次推理失败: %v", err)
		}
		rec("joint", "llm under joint", "second_tps", tps(r2, wall2), "tok/s", "")

		// 联调下 TTS 速度
		refB64 := base64.StdEncoding.EncodeToString(refWAV)
		b, _ := json.Marshal(map[string]any{
			"text": "月光穿过云层落在海面上，远处的灯塔缓慢旋转。", "lang": "zh", "ref_wav_b64": refB64,
		})
		start := time.Now()
		raw, err := SpeechSynthesize("speech_generation", string(b))
		tms := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Logf("联调下 TTS 失败: %v", err)
		} else {
			var out struct {
				NSamples   int `json:"n_samples"`
				SampleRate int `json:"sample_rate"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			dur := float64(out.NSamples) / float64(out.SampleRate)
			rec("joint", "tts under joint", "synth_ms", tms, "ms", fmt.Sprintf("音频 %.2fs", dur))
			rec("joint", "tts under joint", "rtf", tms/1000/dur, "x", "")
		}

		// 联调下 ASR / Embedding 是否仍正常
		start = time.Now()
		if _, err := Transcribe("", refB64, "wav"); err != nil {
			t.Logf("联调下 ASR 失败: %v", err)
		} else {
			rec("joint", "asr under joint", "transcribe_ms", float64(time.Since(start).Microseconds())/1000, "ms", "")
		}
		if _, err := Embedding("", "联调时的嵌入测试"); err != nil {
			t.Logf("联调下嵌入失败: %v", err)
		}
	})

	// ===== 10.1 三模型联调：主模型 + 嵌入 + Qwen TTS 0.6B =====
	t.Run("joint_three", func(t *testing.T) {
		unloadAll()
		time.Sleep(time.Second)
		baseline := vramUsedMiB()

		for _, id := range []string{"text_embedding", "speech_generation", "primary_reasoning"} {
			_, rel, err := Scheduler().Acquire(id)
			if err != nil {
				t.Fatalf("三模型联调装载 %s 失败: %v", id, err)
			}
			rel()
		}
		time.Sleep(time.Second)
		resident := vramUsedMiB()
		rec("joint3", "3 models resident", "vram_total", float64(resident), "MiB",
			fmt.Sprintf("空载 %d，增量 %d（嵌入为 CPU 槽）", baseline, resident-baseline))

		// 四轮独立前缀，避免命中缓存掩盖真实解码速度。
		peak := startVRAMPeak()
		var each []float64
		for i := 0; i < 4; i++ {
			payload := fmt.Sprintf(`{"cache_key":"bench_joint3_%d","messages":[{"role":"user","content":"请写一段介绍星空的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`, i)
			r, wall, err := chatOnce("primary_reasoning", payload)
			if err != nil {
				t.Fatalf("三模型联调下第 %d 轮推理失败: %v", i+1, err)
			}
			v := tps(r, wall)
			each = append(each, v)
			rec("joint3", fmt.Sprintf("decode round %d", i+1), "tps", v, "tok/s",
				fmt.Sprintf("prefill=%.0fms ttft=%.0fms tokens=%d", r.Prefill, r.First, r.Tokens))
		}
		minV, maxV, sum := each[0], each[0], 0.0
		for _, v := range each {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
			sum += v
		}
		avg := sum / float64(len(each))
		rec("joint3", "llm decode", "tps_avg", avg, "tok/s", fmt.Sprintf("4 轮均值，区间 %.1f–%.1f", minV, maxV))
		rec("joint3", "llm decode", "tps_min", minV, "tok/s", "")
		rec("joint3", "llm decode", "tps_max", maxV, "tok/s", "")
		rec("joint3", "llm decode", "peak_vram", float64(peak.finish()), "MiB", "")

		// 同卡 TTS 的实时性
		refB64 := base64.StdEncoding.EncodeToString(refWAV)
		b, _ := json.Marshal(map[string]any{
			"text": "月光穿过云层落在海面上，远处的灯塔缓慢旋转。", "lang": "zh", "ref_wav_b64": refB64,
		})
		start := time.Now()
		raw, err := SpeechSynthesize("speech_generation", string(b))
		tms := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Logf("三模型联调下 TTS 失败: %v", err)
		} else {
			var out struct {
				NSamples   int  `json:"n_samples"`
				SampleRate int  `json:"sample_rate"`
				CacheHit   bool `json:"speaker_cache_hit"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			dur := float64(out.NSamples) / float64(out.SampleRate)
			rec("joint3", "tts under joint", "synth_ms", tms, "ms", fmt.Sprintf("音频 %.2fs，speaker 缓存命中=%v", dur, out.CacheHit))
			rec("joint3", "tts under joint", "rtf", tms/1000/dur, "x", "")
		}

		start = time.Now()
		if _, err := Embedding("", "三模型联调时的嵌入测试"); err != nil {
			t.Logf("三模型联调下嵌入失败: %v", err)
		} else {
			rec("joint3", "embedding under joint", "encode_ms", float64(time.Since(start).Microseconds())/1000, "ms", "")
		}
	})

	// ===== 10.2 端到端流程对比：TTS 常驻 vs 用完即卸载 =====
	// 一轮完整链路 = 主模型输出 192 token 的文本 -> 把该文本交给 TTS 合成 6 s 语音。
	t.Run("joint_flow", func(t *testing.T) {
		unloadAll()
		time.Sleep(time.Second)

		ask := func(tag string) (chatResp, float64) {
			t.Helper()
			payload := fmt.Sprintf(`{"cache_key":"bench_flow_%s","messages":[{"role":"user","content":"请写一段介绍星空的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`, tag)
			r, wall, err := chatOnce("primary_reasoning", payload)
			if err != nil {
				t.Fatalf("主模型推理失败: %v", err)
			}
			return r, wall
		}
		tts := func(_ string) (float64, bool) {
			t.Helper()
			b, _ := json.Marshal(map[string]any{
				"text": "月光穿过云层落在海面上，远处的灯塔缓慢旋转，潮水在礁石之间来回涌动。",
				"lang": "zh", "ref_wav_b64": base64.StdEncoding.EncodeToString(refWAV),
			})
			start := time.Now()
			raw, err := SpeechSynthesize("speech_generation", string(b))
			el := float64(time.Since(start).Microseconds()) / 1000
			if err != nil {
				t.Fatalf("TTS 合成失败: %v", err)
			}
			var out struct {
				CacheHit bool `json:"speaker_cache_hit"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			return el, out.CacheHit
		}

		// 阶段 A：三模型常驻（当前部署形态）。
		for _, id := range []string{"text_embedding", "speech_generation", "primary_reasoning"} {
			_, rel, err := Scheduler().Acquire(id)
			if err != nil {
				t.Fatalf("装载 %s 失败: %v", id, err)
			}
			rel()
		}
		ask("warm_a") // 预热，避免首个请求的 CUDA 图分配影响
		tts("warm_a")

		rA, llmA := ask("a")
		ttsA, hitA := tts("a")
		rec("flow", "A 常驻 LLM", "elapsed_ms", llmA, "ms", fmt.Sprintf("%.1f tok/s", tps(rA, llmA)))
		rec("flow", "A 常驻 TTS", "elapsed_ms", ttsA, "ms", fmt.Sprintf("speaker 缓存命中=%v", hitA))
		rec("flow", "A 一轮总计", "elapsed_ms", llmA+ttsA, "ms", "LLM + TTS")

		// 阶段 B：TTS 用完即卸载，下一轮重新装载。
		tUnload := time.Now()
		okUnload, errUnload := Scheduler().Unload("speech_generation")
		unloadMs := float64(time.Since(tUnload).Microseconds()) / 1000
		if errUnload != nil || !okUnload {
			t.Fatalf("卸载 TTS 失败: %v", errUnload)
		}
		time.Sleep(700 * time.Millisecond)

		rB, llmB := ask("b")
		start := time.Now()
		_, rel, err := Scheduler().Acquire("speech_generation")
		if err != nil {
			t.Fatalf("重新装载 TTS 失败: %v", err)
		}
		rel()
		loadMs := float64(time.Since(start).Microseconds()) / 1000
		ttsB, hitB := tts("b")
		rec("flow", "B 卸载 LLM", "elapsed_ms", llmB, "ms", fmt.Sprintf("%.1f tok/s", tps(rB, llmB)))
		rec("flow", "B TTS 重载", "elapsed_ms", loadMs, "ms", "")
		rec("flow", "B 卸载 TTS", "elapsed_ms", unloadMs, "ms", "")
		rec("flow", "B 冷缓存 TTS", "elapsed_ms", ttsB, "ms", fmt.Sprintf("speaker 缓存命中=%v", hitB))
		rec("flow", "B 一轮总计", "elapsed_ms", llmB+loadMs+ttsB, "ms", "LLM + 重载 + TTS（卸载另计）")

		// 阶段 C：假设 speaker 缓存能跨实例存活（即卸载后不必重编码参考音频），
		// 用「B 的 TTS 耗时减去本次重新编码的时长」估算。
		embedMiss := 0.0
		if !hitB {
			embedMiss = 6954 // 上轮实测：4.62 s 参考音频的 encoder 耗时
		}
		bWithCache := ttsB - embedMiss
		rec("flow", "C 卸载+快照缓存 TTS", "elapsed_ms", bWithCache, "ms", "估算：缓存跨实例存活")
		rec("flow", "C 一轮总计", "elapsed_ms", llmB+loadMs+bWithCache, "ms", "LLM + 重载 + TTS（假设缓存保留）")

		rec("flow", "对比", "A_over_B_ratio", (llmA+ttsA)/(llmB+loadMs+ttsB), "x", "<1 表示常驻更快")
		rec("flow", "对比", "A_over_C_ratio", (llmA+ttsA)/(llmB+loadMs+bWithCache), "x", "<1 表示常驻更快")
	})

	// ===== 10.3 卸载 TTS 后主模型的恢复程度 =====
	// 判断主模型从 23 tok/s 只回到 42 tok/s（而非单独时的 88）是不是因为部分层
	// 被 offload 到 CPU 后没有回迁：卸载并重载主模型再测一次。
	t.Run("joint_flow_reload", func(t *testing.T) {
		unloadAll()
		time.Sleep(time.Second)
		for _, id := range []string{"speech_generation", "primary_reasoning"} {
			_, rel, err := Scheduler().Acquire(id)
			if err != nil {
				t.Fatalf("装载 %s 失败: %v", id, err)
			}
			rel()
		}
		ask := func(tag string) float64 {
			t.Helper()
			payload := fmt.Sprintf(`{"cache_key":"bench_reload_%s","messages":[{"role":"user","content":"请写一段介绍星空的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`, tag)
			r, wall, err := chatOnce("primary_reasoning", payload)
			if err != nil {
				t.Fatalf("主模型推理失败: %v", err)
			}
			return tps(r, wall)
		}
		ask("warm")

		if _, err := Scheduler().Unload("speech_generation"); err != nil {
			t.Fatalf("卸载 TTS 失败: %v", err)
		}
		time.Sleep(700 * time.Millisecond)
		rec("reload", "卸载 TTS 后", "tps", ask("a"), "tok/s", "主模型未重载")

		tUnload := time.Now()
		if _, err := Scheduler().Unload("primary_reasoning"); err != nil {
			t.Fatalf("卸载主模型失败: %v", err)
		}
		unloadMs := float64(time.Since(tUnload).Microseconds()) / 1000
		start := time.Now()
		_, rel, err := Scheduler().Acquire("primary_reasoning")
		if err != nil {
			t.Fatalf("重载主模型失败: %v", err)
		}
		rel()
		loadMs := float64(time.Since(start).Microseconds()) / 1000
		rec("reload", "主模型卸载重载", "unload_ms", unloadMs, "ms", "")
		rec("reload", "主模型卸载重载", "load_ms", loadMs, "ms", "含 KV 快照恢复")
		rec("reload", "重载主模型后", "tps", ask("b"), "tok/s", "已回到单独水平？")
	})

	// ===== 10.4 加载顺序：先主模型后 TTS（正常使用路径）=====
	t.Run("joint_order", func(t *testing.T) {
		unloadAll()
		time.Sleep(time.Second)
		ask := func(tag string) float64 {
			t.Helper()
			payload := fmt.Sprintf(`{"cache_key":"bench_order_%s","messages":[{"role":"user","content":"请写一段介绍星空的文字，尽量详细"}],"max_tokens":192,"temperature":0.2,"thinking":false}`, tag)
			r, wall, err := chatOnce("primary_reasoning", payload)
			if err != nil {
				t.Fatalf("主模型推理失败: %v", err)
			}
			return tps(r, wall)
		}

		start := time.Now()
		_, rel, err := Scheduler().Acquire("primary_reasoning")
		if err != nil {
			t.Fatalf("加载主模型失败: %v", err)
		}
		rel()
		loadMs := float64(time.Since(start).Microseconds()) / 1000
		time.Sleep(700 * time.Millisecond)
		v1 := vramUsedMiB()
		rec("order", "1 仅主模型", "load_ms", loadMs, "ms", fmt.Sprintf("显存 %d MiB", v1))
		rec("order", "1 仅主模型", "tps", ask("a"), "tok/s", "")

		start = time.Now()
		_, rel2, err := Scheduler().Acquire("speech_generation")
		if err != nil {
			t.Fatalf("后加载 TTS 失败: %v", err)
		}
		rel2()
		ttsLoadMs := float64(time.Since(start).Microseconds()) / 1000
		time.Sleep(700 * time.Millisecond)
		v2 := vramUsedMiB()
		rec("order", "2 主模型→TTS", "tts_load_ms", ttsLoadMs, "ms", fmt.Sprintf("显存 %d MiB（+%d）", v2, v2-v1))
		rec("order", "2 主模型→TTS", "tps", ask("b"), "tok/s", "")

		// 该顺序下 TTS 自身的合成速度（权重可能被挤到 CPU）。
		refB64 := base64.StdEncoding.EncodeToString(refWAV)
		synth := func() (float64, float64, bool) {
			t.Helper()
			req, _ := json.Marshal(map[string]any{
				"text": "月光穿过云层落在海面上，远处的灯塔缓慢旋转，潮水在礁石之间来回涌动。",
				"lang": "zh", "ref_wav_b64": refB64,
			})
			start := time.Now()
			raw, err := SpeechSynthesize("speech_generation", string(req))
			el := float64(time.Since(start).Microseconds()) / 1000
			if err != nil {
				t.Fatalf("TTS 合成失败: %v", err)
			}
			var out struct {
				NSamples   int  `json:"n_samples"`
				SampleRate int  `json:"sample_rate"`
				CacheHit   bool `json:"speaker_cache_hit"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			return el, float64(out.NSamples) / float64(out.SampleRate), out.CacheHit
		}
		el1, dur1, hit1 := synth()
		rec("order", "2 TTS 冷合成", "synth_ms", el1, "ms", fmt.Sprintf("音频 %.2fs RTF %.2f 缓存命中=%v", dur1, el1/1000/dur1, hit1))
		el2, dur2, hit2 := synth()
		rec("order", "2 TTS 热合成", "synth_ms", el2, "ms", fmt.Sprintf("音频 %.2fs RTF %.2f 缓存命中=%v", dur2, el2/1000/dur2, hit2))

		if _, err := Scheduler().Unload("speech_generation"); err != nil {
			t.Fatalf("卸载 TTS 失败: %v", err)
		}
		time.Sleep(700 * time.Millisecond)
		v3 := vramUsedMiB()
		rec("order", "3 卸载 TTS 后", "vram", float64(v3), "MiB", "")
		rec("order", "3 卸载 TTS 后", "tps", ask("c"), "tok/s", "")
	})

	writeBenchArtifacts(t, outDir)
}

func writeBenchArtifacts(t *testing.T, outDir string) {
	t.Helper()
	ts := time.Now().Format("20060102-150405")
	jb, _ := json.MarshalIndent(map[string]any{
		"generated_at": time.Now().Format(time.RFC3339),
		"rows":         benchRows,
	}, "", "  ")
	jsonPath := filepath.Join(outDir, "selenode_bench_"+ts+".json")
	if err := os.WriteFile(jsonPath, jb, 0o644); err != nil {
		t.Logf("写入 JSON 失败: %v", err)
	}

	var md strings.Builder
	md.WriteString("# 月枢统一推理框架性能基线\n\n")
	md.WriteString("生成时间：")
	md.WriteString(time.Now().Format("2006-01-02 15:04:05"))
	md.WriteString("\n\n")
	md.WriteString("| 分组 | 对象 | 指标 | 值 | 单位 | 备注 |\n|---|---|---|---|---|---|\n")
	for _, r := range benchRows {
		md.WriteString(fmt.Sprintf("| %s | %s | %s | %.2f | %s | %s |\n",
			r.Group, r.Item, r.Metric, r.Value, r.Unit, r.Note))
	}
	mdPath := filepath.Join(outDir, "selenode_bench_"+ts+".md")
	if err := os.WriteFile(mdPath, []byte(md.String()), 0o644); err != nil {
		t.Logf("写入 Markdown 失败: %v", err)
	}
	t.Logf("基准结果已写入 %s 与 %s", jsonPath, mdPath)
}
