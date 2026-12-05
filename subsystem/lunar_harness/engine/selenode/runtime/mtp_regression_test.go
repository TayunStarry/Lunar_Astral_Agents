//go:build windows

package runtime

// mtp_regression_test.go MTP 开/关对照：同一模型、同一提示词，只改
// spec_draft_max（-1 关闭 / 2 开启），比较解码速度与草稿接受率。
// 需要设置 HT_MTP=1。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// rewritePrimarySpec 只改主模型块里的 spec_draft_max，其余配置保持原样。
func rewritePrimarySpec(text string, value int) string {
	lines := strings.Split(text, "\n")
	inPrimary := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "- id: primary_reasoning") {
			inPrimary = true
			continue
		}
		if inPrimary && strings.HasPrefix(strings.TrimSpace(line), "- id: ") {
			inPrimary = false
		}
		if inPrimary && strings.HasPrefix(strings.TrimSpace(line), "spec_draft_max:") {
			lines[i] = "  spec_draft_max: " + strconv.Itoa(value)
		}
	}
	return strings.Join(lines, "\n")
}

// mtpPhase 跑一种配置：先热身一次，再对同一提示词计时。
func mtpPhase(t *testing.T, root string, base string, spec int, tag string) (speed float64, accept float64, accepted, proposed int) {
	t.Helper()
	cfg := rewritePrimarySpec(base, spec)
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatalf("写入临时模型配置失败: %v", err)
	}
	if err := Init(path, filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("%s 初始化失败: %v", tag, err)
	}
	defer Shutdown()

	warm := `{"cache_key":"mtp_warm_` + tag + `","messages":[{"role":"user","content":"只回复数字 3"}],"max_tokens":8,"temperature":0.2,"thinking":false}`
	if _, _, err := chatOnce("primary_reasoning", warm); err != nil {
		t.Fatalf("%s 热身失败: %v", tag, err)
	}
	payload := `{"cache_key":"mtp_measure_` + tag + `","messages":[{"role":"user","content":"请写一段介绍月亮与潮汐关系的文字，尽量详细"}],"max_tokens":160,"temperature":0.2,"thinking":false}`
	r, wall, err := chatOnce("primary_reasoning", payload)
	if err != nil {
		t.Fatalf("%s 推理失败: %v", tag, err)
	}
	speed = tps(r, wall)
	accepted, proposed = r.Accepted, r.Proposed
	if proposed > 0 {
		accept = float64(accepted) * 100 / float64(proposed)
	}
	t.Logf("%s: tps=%.2f tok/s accepted=%d/%d (%.2f%%)", tag, speed, accepted, proposed, accept)
	return speed, accept, accepted, proposed
}

// TestMTPToggle 对照 MTP 关闭（spec_draft_max=-1）与开启（2）的解码表现。
func TestMTPToggle(t *testing.T) {
	if os.Getenv("HT_MTP") != "1" {
		t.Skip("未设置 HT_MTP=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	base, err := os.ReadFile(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Fatalf("读取模型配置失败: %v", err)
	}

	offTps, _, offAccepted, offProposed := mtpPhase(t, root, string(base), -1, "off")
	onTps, onAccept, onAccepted, onProposed := mtpPhase(t, root, string(base), 2, "on")

	if onProposed == 0 {
		t.Fatalf("开启 MTP 后没有草稿提案（accepted=%d proposed=%d）", onAccepted, onProposed)
	}
	if offProposed != 0 {
		t.Fatalf("关闭 MTP 后仍有草稿提案：%d/%d", offAccepted, offProposed)
	}
	if onTps <= offTps {
		t.Fatalf("MTP 未提速：关闭 %.2f tok/s，开启 %.2f tok/s", offTps, onTps)
	}
	t.Logf("MTP 提速：%.2f → %.2f tok/s（+%.1f%%），接受率 %.2f%%",
		offTps, onTps, (onTps/offTps-1)*100, onAccept)
}
