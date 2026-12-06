package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestZZQwen4ReuseEquivalent 临时探针：同一 prompt 的冷跑与命中跑必须给出同一串 token。
// 命中会走「状态快照恢复 + 末位 logits 复用」，任何状态漏恢复都会在这里当场分叉。
func TestZZQwen4ReuseEquivalent(t *testing.T) {
	if os.Getenv("HT_ZZ_PROBE") != "1" {
		t.Skip("未设置 HT_ZZ_PROBE=1")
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
	sys := "你是一个严谨的测试助手。以下是长期稳定的规则说明，请务必遵守：" +
		strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
	ask := func(key, user string) (cached, prompt int, text string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"cache_key":      key,
			"cache_priority": 1,
			"messages": []map[string]string{
				{"role": "system", "content": sys},
				{"role": "user", "content": user},
			},
			"max_tokens": 24, "temperature": 0.2, "seed": 12345, "thinking": false,
		})
		raw, err := Chat("primary_reasoning", string(payload), nil)
		if err != nil {
			t.Fatalf("对话失败: %v", err)
		}
		var out struct {
			Prompt int    `json:"prompt_tokens"`
			Cached int    `json:"cached_tokens"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		return out.Cached, out.Prompt, out.Text
	}

	c1, p1, t1 := ask("probe_a", "用三十字说明月亮为什么会发光")
	_, _, _ = ask("probe_b", "只回复数字 2")
	c2, p2, t2 := ask("probe_a", "用三十字说明月亮为什么会发光")
	t.Logf("cold: cached=%d/%d text=%q", c1, p1, t1)
	t.Logf("warm: cached=%d/%d text=%q", c2, p2, t2)
	if c1 != 0 {
		t.Fatalf("首次不应命中: %d", c1)
	}
	if c2 <= 0 {
		t.Fatalf("切回后应命中: %d", c2)
	}
	if t1 != t2 {
		t.Fatalf("命中前后输出不一致:\n cold=%q\n warm=%q", t1, t2)
	}

	// 部分命中：多轮 payload 在已缓存前缀之后追加，尾部要靠恢复的循环状态续算。
	askMulti := func(key string) (cached, prompt int, text string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"cache_key":      key,
			"cache_priority": 1,
			"messages": []map[string]string{
				{"role": "system", "content": sys},
				{"role": "user", "content": "用三十字说明月亮为什么会发光"},
				{"role": "assistant", "content": t1},
				{"role": "user", "content": "再补充一句潮汐的影响"},
			},
			"max_tokens": 24, "temperature": 0.2, "seed": 12345, "thinking": false,
		})
		raw, err := Chat("primary_reasoning", string(payload), nil)
		if err != nil {
			t.Fatalf("多轮对话失败: %v", err)
		}
		var out struct {
			Prompt int    `json:"prompt_tokens"`
			Cached int    `json:"cached_tokens"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		return out.Cached, out.Prompt, out.Text
	}
	mc, mp, mt := askMulti("probe_m_cold")
	mc3, mp3, mt3 := askMulti("probe_m_cold2")
	mc2, mp2, mt2 := askMulti("probe_a")
	t.Logf("multi cold: cached=%d/%d text=%q", mc, mp, mt)
	t.Logf("multi cold2: cached=%d/%d text=%q", mc3, mp3, mt3)
	t.Logf("multi warm: cached=%d/%d text=%q", mc2, mp2, mt2)
	if mc != 0 {
		t.Fatalf("多轮首次不应命中: %d", mc)
	}
	if mt != mt3 {
		t.Fatalf("两次冷跑不一致（不是复用引起）:\n a=%q\n b=%q", mt, mt3)
	}

	// 对齐实验：让检查点长度落在 prefill 分块（32）的边界上，
	// 使「恢复后 prefill 尾部」与冷跑的分块完全一致；若仍然分叉，就是状态恢复有错。
	askChat := func(key string, msgs []map[string]string) (cached, prompt int, text string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"cache_key": key, "cache_priority": 1,
			"messages":  msgs,
			"max_tokens": 24, "temperature": 0.2, "seed": 12345, "thinking": false,
		})
		raw, err := Chat("primary_reasoning", string(payload), nil)
		if err != nil {
			t.Fatalf("对话失败: %v", err)
		}
		var out struct {
			Prompt int    `json:"prompt_tokens"`
			Cached int    `json:"cached_tokens"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		return out.Cached, out.Prompt, out.Text
	}
	sysF := "你是一个严谨的测试助手。以下是长期稳定的规则说明，请务必遵守：" +
		strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
	userF := "用三十字说明月亮为什么会发光"
	_, p0, _ := askChat("probe_pad_measure", []map[string]string{
		{"role": "system", "content": sysF}, {"role": "user", "content": userF}})
	pad := (32 - p0%32) % 32
	userF += strings.Repeat("甲", pad)
	base := []map[string]string{
		{"role": "system", "content": sysF}, {"role": "user", "content": userF}}
	fc, fp, ft := askChat("probe_fill_cold", base)
	sc, sp, st := askChat("probe_fill_a", base)
	t.Logf("aligned base: pad=%d cold=%d/%d warm=%d/%d", pad, fc, fp, sc, sp)
	if fp%32 != 0 {
		t.Logf("对齐失败（prompt=%d 不是 32 的倍数），本段结论仅供参考", fp)
	}
	if st != ft {
		t.Fatalf("对齐后全量命中输出不一致:\n cold=%q\n warm=%q", ft, st)
	}
	tailUser := "再补充一句潮汐的影响"
	turn := append(append([]map[string]string{}, base...),
		map[string]string{"role": "assistant", "content": ft},
		map[string]string{"role": "user", "content": tailUser})
	// 先把 probe_fill_a 的检查点落地：换到另一个标识再切回来。
	_, _, _ = askChat("probe_fill_b", base)
	tc, tp, tt := askChat("probe_fill_cold2", turn)
	wc, wp, wt := askChat("probe_fill_a", turn)
	t.Logf("aligned tail: cold=%d/%d warm=%d/%d", tc, tp, wc, wp)
	if tt != wt {
		t.Fatalf("对齐后部分命中输出不一致:\n cold=%q\n warm=%q", tt, wt)
	}
	if mc2 <= 0 {
		t.Fatalf("多轮切回后应部分命中: %d", mc2)
	}
	if mt != mt2 {
		t.Logf("未对齐的部分命中输出有差异（分块边界数值差）: cold=%q warm=%q", mt, mt2)
	}
}
