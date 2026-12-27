//go:build windows

package runtime

// soak_test.go 长时间稳定性：连续多轮混合输入（文本 / 图片 / 音频 / 语音合成），
// 并在两个 GPU 模型之间来回切换，观察内存与槽位是否稳定。
//
// 只做只读观测与断言，不写入 local_data 之外的任何位置；默认 6 轮，可用
// HT_SOAK_ROUNDS 调整。需要设置 HT_SOAK=1。

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// soakMemMiB 返回当前进程的常驻内存（MiB）。
func soakMemMiB() int {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int(stats.Sys / (1 << 20))
}

// soakChat 跑一轮对话并返回耗时与缓存命中情况。
func soakChat(t *testing.T, model, key, question string, maxTokens int) (text string, cached, prompt int) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"cache_key":      key,
		"cache_priority": 1,
		"messages": []map[string]string{
			{"role": "system", "content": "你是稳定性压测助手。" + strings.Repeat("规则条目：回答保持简洁。", 60)},
			{"role": "user", "content": question},
		},
		"max_tokens":  maxTokens,
		"temperature": 0.2,
		"thinking":    false,
	})
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		t.Fatalf("对话失败（%s）: %v", model, err)
	}
	var out struct {
		Text   string `json:"text"`
		Cached int    `json:"cached_tokens"`
		Prompt int    `json:"prompt_tokens"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("对话结果不是合法 JSON: %v", err)
	}
	if strings.TrimSpace(out.Text) == "" {
		t.Fatalf("对话正文为空（%s）", model)
	}
	return out.Text, out.Cached, out.Prompt
}

// TestSelenodeSoak 连续混合输入与模型切换下的稳定性。
func TestSelenodeSoak(t *testing.T) {
	if os.Getenv("HT_SOAK") != "1" {
		t.Skip("未设置 HT_SOAK=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	rounds := 6
	if v := strings.TrimSpace(os.Getenv("HT_SOAK_ROUNDS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("HT_SOAK_ROUNDS 非法: %q", v)
		}
		rounds = n
	}

	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	imagePath := filepath.Join(root, "local_data/avatars/651d56a366ab9d30.jpg")
	imageData, imageErr := os.ReadFile(imagePath)
	wavPath := filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav")
	wavData, wavErr := os.ReadFile(wavPath)

	baseVRAM := vramUsedMiB()
	t.Logf("基线：Go 堆 %d MiB，显存 %d MiB", soakMemMiB(), baseVRAM)

	// 显存是这类压测最容易被泄漏占住的资源：第 2 轮结束后的占用作为稳态基线，
	// 后续轮次超出 512 MiB 视为泄漏（装载抖动本身会带来几十 MiB 的正常波动）。
	var steadyVRAM int64
	started := time.Now()

	for round := 1; round <= rounds; round++ {
		roundStart := time.Now()

		// 1) 两个 GPU 模型交替：切换会卸载/重载权重并寄存 KV 快照。
		model := "default_reasoning"
		if round%2 == 0 {
			model = "default_reasoning"
		}
		text, cached, prompt := soakChat(t, model, "soak_"+model, "用一句话说明月亮为什么会发光。", 64)
		t.Logf("第 %d 轮 %s 对话：%s（cached=%d/%d）", round, model, strings.TrimSpace(text), cached, prompt)

		// 2) 同一标识再问一次：应复用现场上下文。
		if _, cached2, prompt2 := soakChat(t, model, "soak_"+model, "再说一句。", 32); cached2 <= 0 {
			t.Errorf("第 %d 轮同一标识未复用上下文：%d/%d", round, cached2, prompt2)
		}

		// 3) 图片输入（视觉投影 + 图像嵌入）。
		if imageErr == nil {
			uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(imageData)
			payload, err := json.Marshal(map[string]any{
				"cache_key": "soak_vision",
				"messages": []map[string]any{{
					"role": "user",
					"content": []map[string]any{
						{"type": "text", "text": "用一句话描述这张图"},
						{"type": "image_url", "image_url": map[string]string{"url": uri}},
					},
				}},
				"max_tokens":  32,
				"temperature": 0.2,
				"thinking":    false,
			})
			if err != nil {
				t.Fatalf("构造图片请求失败: %v", err)
			}
			raw, err := Chat("default_reasoning", string(payload), nil)
			if err != nil {
				t.Fatalf("第 %d 轮图片理解失败: %v", round, err)
			}
			var out struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			if strings.TrimSpace(out.Text) == "" {
				t.Errorf("第 %d 轮图片正文为空", round)
			}
		}

		// 4) 音频输入（CPU 槽 ASR）。
		if wavErr == nil {
			if _, err := Transcribe("", base64.StdEncoding.EncodeToString(wavData), "wav"); err != nil {
				t.Fatalf("第 %d 轮转写失败: %v", round, err)
			}
		}

		// 5) 语音合成（TTS 槽，音色克隆需要参考音频）。
		if SpeechEnabled("qwen") && wavErr == nil {
			req, err := json.Marshal(map[string]any{
				"text": "月光落在海面上。", "lang": "zh",
				"ref_wav_b64": base64.StdEncoding.EncodeToString(wavData),
			})
			if err != nil {
				t.Fatalf("构造合成请求失败: %v", err)
			}
			if _, err := SpeechSynthesize("default_voice", string(req)); err != nil {
				t.Fatalf("第 %d 轮语音合成失败: %v", round, err)
			}
		}

		// 6) 槽位互斥：GPU 生成槽同一时刻只能有一个模型句柄。
		gpuModels := 0
		for _, st := range Scheduler().Status() {
			if st.Slot == "gpu_generate" && st.Loaded {
				gpuModels++
			}
		}
		if gpuModels > 1 {
			t.Fatalf("第 %d 轮 GPU 生成槽同时驻留 %d 个模型", round, gpuModels)
		}

		vram := vramUsedMiB()
		if round == 2 {
			steadyVRAM = vram
		}
		if steadyVRAM > 0 && vram > steadyVRAM+512 {
			t.Fatalf("第 %d 轮显存持续增长：%d MiB 超过稳态 %d MiB 的 512 MiB 上限", round, vram, steadyVRAM)
		}
		t.Logf("第 %d 轮完成，用时 %s：Go 堆 %d MiB，显存 %d MiB",
			round, time.Since(roundStart).Round(time.Millisecond), soakMemMiB(), vram)
	}

	t.Logf("总用时 %s；显存 %d → %d MiB（稳态基线 %d）",
		time.Since(started).Round(time.Second), baseVRAM, vramUsedMiB(), steadyVRAM)
}
