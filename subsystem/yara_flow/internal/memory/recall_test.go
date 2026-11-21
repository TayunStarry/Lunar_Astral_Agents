package memory

import "testing"

// TestFuseRecallWeightedRRF 验证语义 + FTS 两路融合：
// 两路都命中的条目应排在只命中一路的条目之前，且权重按 0.7/0.3 生效。
func TestFuseRecallWeightedRRF(t *testing.T) {
	m := &Memory{cfg: DefaultConfig()}
	vectorItems := []RecallItem{
		{Kind: KindFact, ID: 1, Score: 0.90},
		{Kind: KindFact, ID: 2, Score: 0.60},
	}
	keywordItems := []RecallItem{
		{Kind: KindFact, ID: 2, Score: 0.90},
		{Kind: KindFact, ID: 3, Score: 0.50},
	}

	out := m.fuseRecall(vectorItems, keywordItems)
	if len(out) != 3 {
		t.Fatalf("融合后应有 3 条，实际 %d", len(out))
	}
	if out[0].ID != 2 {
		t.Fatalf("两路都命中的 ID=2 应排第一，实际首位 ID=%d", out[0].ID)
	}
	if out[1].ID != 1 || out[2].ID != 3 {
		t.Fatalf("其余顺序应为 1,3，实际 %d,%d", out[1].ID, out[2].ID)
	}
	if out[0].MatchedBy != "fusion" {
		t.Fatalf("融合条目标记应为 fusion，实际 %q", out[0].MatchedBy)
	}

	// 按算法手算：ID2 = 0.7*(61/62) + 0.3*(61/61)，ID1 = 0.7*1，ID3 = 0.3*(61/62)。
	const eps = 1e-6
	if diff := float64(out[0].Score) - (0.7*61.0/62.0 + 0.3); diff > eps || diff < -eps {
		t.Fatalf("ID2 融合分不符: %f", out[0].Score)
	}
	if diff := float64(out[1].Score) - 0.7; diff > eps || diff < -eps {
		t.Fatalf("ID1 融合分不符: %f", out[1].Score)
	}
}

// TestMaxRawScore 确认触发稀疏通道用最高原始分判断。
func TestMaxRawScore(t *testing.T) {
	items := []RecallItem{{Score: 0.2}, {Score: 0.61}, {Score: 0.4}}
	if got := maxRawScore(items); got != 0.61 {
		t.Fatalf("maxRawScore = %v, want 0.61", got)
	}
	if got := maxRawScore(nil); got != 0 {
		t.Fatalf("空列表应为 0，实际 %v", got)
	}
}
