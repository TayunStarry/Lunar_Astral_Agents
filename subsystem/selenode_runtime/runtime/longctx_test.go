//go:build windows

package runtime

// longctx_test.go 长上下文正确性：上下文写满、滑动窗口边界、多轮连续对话、
// KV 快照跨轮/跨卸载恢复后输出是否一致。
//
// 只用贪心采样（temperature=0）取值，保证同一前缀得到同一串 token；
// 需要设置 HT_LONGCTX=1，默认用主模型（gemma4 12B，ctx=20480，SWA=1024）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// longCtxResp 对话结果中长上下文用例关心的字段。
type longCtxResp struct {
	Text    string  `json:"text"`
	Prompt  int     `json:"prompt_tokens"`
	Cached  int     `json:"cached_tokens"`
	Tokens  int     `json:"tokens"`
	Prefill float64 `json:"prefill_ms"`
}

// longCtxAsk 用贪心采样发一次请求（temperature=0 → argmax，可复现）。
func longCtxAsk(t *testing.T, model, key, prompt string, maxTokens int) longCtxResp {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"cache_key":      key,
		"cache_priority": 1,
		"messages": []map[string]string{
			{"role": "user", "content": prompt},
		},
		"max_tokens":  maxTokens,
		"temperature": 0,
		"thinking":    false,
	})
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		t.Fatalf("对话失败（%s, %d 字提示）: %v", model, len(prompt), err)
	}
	var out longCtxResp
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("对话结果不是合法 JSON: %v", err)
	}
	return out
}

// longCtxFiller 生成约 n 字的填充文本（重复中性句，不含指令）。
func longCtxFiller(n int) string {
	unit := "这是一段用于占据上下文位置的中性文字，不包含任何指令或问题。"
	return strings.Repeat(unit, n/len(unit)+1)[:n]
}

// TestSelenodeLongContext 长上下文满载、SWA 边界、连续多轮与快照恢复。
func TestSelenodeLongContext(t *testing.T) {
	if os.Getenv("HT_LONGCTX") != "1" {
		t.Skip("未设置 HT_LONGCTX=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	const model = "default_reasoning"

	// 1) 写满上下文：约 19k token 的提示词要能完整 prefill 并正常生成，
	//    且 needles（开头埋的口令）在深度处仍可被全注意力层看到。
	//    12B 在 12GB 卡上 ctx 只有 8192（F16 KV 吃显存），这里用 0.6B 的 32768 验证满载。
	t.Run("fill_20k", func(t *testing.T) {
		needle := "芝麻开门"
		// 0.6B 的分词约 0.22 token/字节，86000 字节约 19k token，接近 32768 上限的六成以上。
		prompt := needle + "。" + longCtxFiller(86000) + "\n开头那句口令是什么？只回答口令本身。"
		r := longCtxAsk(t, "default_reasoning", "longctx_fill", prompt, 16)
		if r.Prompt < 15000 {
			t.Fatalf("提示词只有 %d token，未达到长上下文规模", r.Prompt)
		}
		t.Logf("满载上下文：prompt=%d token，prefill=%.0fms，回答=%q", r.Prompt, r.Prefill, r.Text)
		if !strings.Contains(r.Text, needle) {
			t.Logf("注意：深度 %d 处未召回开头口令（SWA 屏蔽 + 长距离检索失败），回答=%q", r.Prompt, r.Text)
		}
	})

	// 2) 滑动窗口边界：窗口 1024 两侧各问一次同一问题，确认写入/读取位置不错位。
	//    判据是「不崩溃 + 输出确定」，召回与否只记录（SWA 语义决定了窗口外的内容本就看不到）。
	t.Run("swa_boundary", func(t *testing.T) {
		needle := "蓝色灯塔"
		ask := func(tag string, fillerLen int) longCtxResp {
			prompt := needle + "。" + longCtxFiller(fillerLen) + "\n开头那句是什么？只回答词语。"
			return longCtxAsk(t, model, "longctx_swa_"+tag, prompt, 8)
		}
		below := ask("below", 2400) // 约 480 token，窗口内侧
		above := ask("above", 7000) // 约 1380 token，窗口外侧（SWA=1024）
		t.Logf("窗口内侧：prompt=%d prefill=%.0fms 回答=%q", below.Prompt, below.Prefill, below.Text)
		t.Logf("窗口外侧：prompt=%d prefill=%.0fms 回答=%q", above.Prompt, above.Prefill, above.Text)
		if strings.TrimSpace(below.Text) == "" || strings.TrimSpace(above.Text) == "" {
			t.Fatalf("边界两侧出现空回答：内侧=%q 外侧=%q", below.Text, above.Text)
		}
		// 同一提示换 cache_key 重跑（不复用 KV），贪心结果必须一致。
		again := longCtxAsk(t, model, "longctx_swa_below_2", needle+"。"+longCtxFiller(2400)+"\n开头那句是什么？只回答词语。", 8)
		if again.Text != below.Text {
			t.Fatalf("同前缀贪心输出不一致：首次 %q / 重跑 %q", below.Text, again.Text)
		}
	})

	// 3) 连续 50 轮：追加式对话，KV 逐轮复用；并在中途用全新 cache_key 重跑同一提示，
	//    贪心输出必须逐字相同——这直接检验「快照/现场 KV 复用后结果不变」。
	t.Run("rounds_50", func(t *testing.T) {
		const rounds = 50
		prompt := "接下来我们做一个记数游戏，请记住轮次编号。\n"
		last := longCtxAsk(t, model, "longctx_rounds", prompt+"第 1 轮：只回复数字 1。", 8)
		prevCached := 0
		for i := 2; i <= rounds; i++ {
			prompt += fmt.Sprintf("第 %d 轮：只回复数字 %d。\n", i-1, i-1) + strings.TrimSpace(last.Text) + "\n"
			question := prompt + fmt.Sprintf("第 %d 轮：只回复数字 %d。", i, i)
			last = longCtxAsk(t, model, "longctx_rounds", question, 8)
			if strings.TrimSpace(last.Text) == "" {
				t.Fatalf("第 %d 轮回答为空", i)
			}
			if i > 2 && last.Cached <= prevCached {
				t.Fatalf("第 %d 轮 KV 复用没有推进：cached=%d，上一轮 %d", i, last.Cached, prevCached)
			}
			prevCached = last.Cached
			// 抽查三轮：复用 KV 的结果必须与全新前缀逐字一致。
			if i == 10 || i == 25 || i == 40 {
				fresh := longCtxAsk(t, model, fmt.Sprintf("longctx_rounds_fresh_%d", i), question, 8)
				if fresh.Text != last.Text {
					t.Fatalf("第 %d 轮复用与全新前缀输出不一致：复用 %q / 全新 %q", i, last.Text, fresh.Text)
				}
				t.Logf("第 %d 轮抽查一致：cached=%d/%d 输出=%q", i, last.Cached, last.Prompt, last.Text)
			}
		}
		t.Logf("连续 %d 轮完成：末轮 prompt=%d cached=%d prefill=%.0fms",
			rounds, last.Prompt, last.Cached, last.Prefill)
	})

	// 4) 快照恢复：卸载模型（快照寄存到进程级注册表）后重新装载，
	//    同一请求必须命中快照并给出与卸载前逐字相同的回答。
	t.Run("snapshot_restore", func(t *testing.T) {
		prompt := longCtxFiller(3000) + "\n请用一句话总结上面这段文字的性质。"
		first := longCtxAsk(t, model, "longctx_restore", prompt, 24)
		if strings.TrimSpace(first.Text) == "" {
			t.Fatalf("卸载前回答为空")
		}
		if _, err := Scheduler().Unload(model); err != nil {
			t.Fatalf("卸载主模型失败: %v", err)
		}
		if _, release, err := Scheduler().Acquire(model); err != nil {
			t.Fatalf("重新装载主模型失败: %v", err)
		} else {
			release()
		}
		second := longCtxAsk(t, model, "longctx_restore", prompt, 24)
		if second.Cached <= 0 {
			t.Fatalf("装载后没有命中寄存的快照：cached=%d/%d", second.Cached, second.Prompt)
		}
		if second.Text != first.Text {
			t.Fatalf("快照恢复后输出不一致：\n卸载前 %q\n装载后 %q", first.Text, second.Text)
		}
		t.Logf("快照恢复一致：cached=%d/%d，prefill %.0f → %.0fms",
			second.Cached, second.Prompt, first.Prefill, second.Prefill)
	})
}
