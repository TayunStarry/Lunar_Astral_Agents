package psyche

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
)

// 这条测试真实调用配置里的模型，默认跳过；设置 YARAFLOW_LIVE_E2E=1 才跑。
// 用同一段群聊上下文连跑 3 轮，打印原句、与最近发言的 3-gram/LCS 重合比例、emoji 数量，
// 并检查共享回复器约束（复读与 emoji 上限）是否生效。
//
//	$env:YARAFLOW_LIVE_E2E="1"
//	go test ./internal/psyche -run TestLiveSpeakExpression -count=1 -v -timeout 15m
func TestLiveSpeakExpression(t *testing.T) {
	if os.Getenv("YARAFLOW_LIVE_E2E") != "1" {
		t.Skip("真实模型表达约束测试：设置 YARAFLOW_LIVE_E2E=1 才运行")
	}

	repoRoot := findRepoRoot(t)
	appWorkDir := filepath.Dir(repoRoot)
	if _, err := os.Stat(filepath.Join(appWorkDir, "local_data", "lunar_config.json")); err != nil {
		t.Skipf("找不到真实模型配置：%v", err)
	}
	restoreLLM := loadRealLLMConfig(t, repoRoot, appWorkDir)
	defer restoreLLM()

	provider := llm.NewRandomModelProvider("tool_use")
	if provider == nil || !llm.HasTaskModels("tool_use") {
		t.Skip("配置里没有 tool_use 模型池")
	}

	groupName := "测试群"
	recent := []string{
		"月华：这表情包雨下得也太密了吧……全靠眼神交流🤣",
		"岩琪月：哈哈哈，屏幕上全是图，我都找不到字了",
		"小明：谁再发表情包我就要疯了",
	}
	now := time.Now()
	state := State{Boredom: 0.7, Curiosity: 0.4, Social: 0.7, Expression: 0.8, Energy: 0.8}

	type round struct {
		text    string
		overlap float64
		emoji   int
	}

	run := func() []round {
		spk := NewSpeaker(provider)
		var out []round
		var self []string
		for i := 0; i < 3; i++ {
			opts := SpeakOptions{
				MaxLen:          60,
				MaxEmoji:        1,
				RepeatWindow:    5,
				RepeatThreshold: expression.DefaultOverlapThreshold,
				RecentSelf:      append([]string(nil), self...),
			}
			text, _, err := spk.Generate(context.Background(), state, nil, groupName, recent, SelfCard{}, now, "", opts)
			if err != nil {
				t.Fatalf("第 %d 轮失败: %v", i+1, err)
			}
			ov := expression.OverlapWithRecent(text, self)
			out = append(out, round{text: text, overlap: ov.Ratio, emoji: expression.CountEmoji(text)})
			self = append(self, text)
		}
		return out
	}

	rounds := run()

	var b strings.Builder
	emojiTotal := 0
	maxOverlap := 0.0
	for i, r := range rounds {
		emojiTotal += r.emoji
		if r.overlap > maxOverlap {
			maxOverlap = r.overlap
		}
		fmt.Fprintf(&b, "第%d轮 | overlap=%.2f emoji=%d | %s\n", i+1, r.overlap, r.emoji, r.text)
	}
	fmt.Fprintf(&b, "合计 | emoji=%d 条 | 最大重合=%.2f", emojiTotal, maxOverlap)
	t.Logf("同一段群聊上下文，连跑 3 轮：\n%s", b.String())

	// 必须满足共享约束：emoji 不超过 1 个/条，且不与最近发言复读。
	for i, r := range rounds {
		if r.emoji > 1 {
			t.Fatalf("第 %d 轮 emoji 超过 1 个: %s", i+1, r.text)
		}
		if r.overlap >= expression.DefaultOverlapThreshold {
			t.Fatalf("第 %d 轮复读（overlap=%.2f）: %s", i+1, r.overlap, r.text)
		}
	}
}
