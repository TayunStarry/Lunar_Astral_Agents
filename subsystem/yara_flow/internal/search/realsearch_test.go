package websearch

import (
	"context"
	"testing"
	"time"
)

// TestEngineRealSearch 调用真实引擎注册表做联网搜索，打印每个引擎的原始返回与耗时，
// 用于观察"程序搜索到底返回了什么"（复现/验证搜索质量与卡顿）。
func TestEngineRealSearch(t *testing.T) {
	queries := []string{
		"钛宇·星光阁",
		"OpenAI GPT-5 什么时候发布",
	}
	start := time.Now()
	reg := newEngineRegistry(defaultConfig, func(format string, args ...any) {
		t.Logf(format, args...)
	})
	t.Logf("=== 引擎初始化耗时 %v ===", time.Since(start).Round(time.Millisecond))

	for _, q := range queries {
		t.Logf("==================== 查询: %q ====================", q)
		st := time.Now()
		items, err := reg.search(context.Background(), q, 10, false)
		t.Logf(">>> 引擎阶段耗时 %v, err=%v, 融合后 %d 条", time.Since(st).Round(time.Millisecond), err, len(items))
		if err != nil {
			t.Logf(">>> 引擎阶段失败: %v", err)
			continue
		}
		t.Logf("--- 相关门(关键词兜底)过滤后 ---")
		gated := keywordGate(items, q)
		t.Logf(">>> 过滤后 %d 条（原始 %d 条）", len(gated), len(items))
		for i, it := range gated {
			t.Logf("  [%d] %s | %s | %s", i+1, it.Title, it.URL, it.Snippet)
			if i >= 4 {
				break
			}
		}
		if len(gated) == 0 {
			t.Logf(">>> 无相关结果 → 应按弱证据拒答返回 '未找到相关信息'")
		}
	}
}
