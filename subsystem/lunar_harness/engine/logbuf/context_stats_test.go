package logbuf

import "testing"

func TestModelContextUsageTracksLatestPrompt(t *testing.T) {
	const model = "context_stats_test_model"
	t.Cleanup(func() {
		modelContextMu.Lock()
		delete(modelContexts, model)
		modelContextMu.Unlock()
	})
	if _, ok := ModelContextUsage(model); ok {
		t.Fatal("未观测时应返回 ok=false")
	}
	RecordModelContext(model, 6629)
	if used, ok := ModelContextUsage(model); !ok || used != 6629 {
		t.Fatalf("上下文占用应更新为 6629，实际 used=%d ok=%v", used, ok)
	}
	RecordModelContext(model, 7200)
	if used, ok := ModelContextUsage(model); !ok || used != 7200 {
		t.Fatalf("上下文占用应刷新为最新值 7200，实际 used=%d ok=%v", used, ok)
	}
	RecordModelContext(model, 0)
	if used, ok := ModelContextUsage(model); !ok || used != 7200 {
		t.Fatalf("非法 0 值不应覆盖已有上下文占用，实际 used=%d ok=%v", used, ok)
	}
}
