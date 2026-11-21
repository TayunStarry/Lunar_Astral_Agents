package tool

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"YaraFlow/internal/llm"
)

// TestEmbeddingGateSimilarity 用真实 bge-m3 嵌入，测量"钛宇·星光阁"与
// (a) Bing 返回的钛金属垃圾结果 (b) 正确结果（起点作者） 的余弦相似度，
// 验证语义相关门 min_score=0.35 为何放行垃圾。
func TestEmbeddingGateSimilarity(t *testing.T) {
	// 相对包目录回到仓库根，避免依赖某台机器的绝对路径。
	if err := os.Chdir("../../.."); err != nil {
		t.Fatalf("chdir err: %v", err)
	}
	// 这是依赖真实嵌入模型与本机配置的诊断用例；没有配置时跳过，避免生成空配置或误报失败。
	if _, err := os.Stat(filepath.Join("local_data", "lunar_config.json")); os.IsNotExist(err) {
		t.Skip("未找到 local_data/lunar_config.json，跳过真实嵌入诊断")
	}
	if err := llm.LoadConfig(); err != nil {
		t.Skipf("LoadConfig 失败，跳过真实嵌入诊断: %v", err)
	}
	adapter := newEmbeddingProviderAdapter()
	if adapter == nil {
		t.Skip("嵌入模型未配置，跳过真实嵌入诊断")
	}
	query := "钛宇·星光阁"
	candidates := []struct {
		label string
		text  string
	}{
		{"钛-金属百科(Bing垃圾1)", "钛-金属百科 钛是一种金属元素，化学符号Ti，属于元素周期表上的IVB族金属元素。钛的发现和发展历程，钛的用途和应用领域。"},
		{"钛_化工百科(Bing垃圾2)", "钛_化工百科 - ChemBK 通过浮阀塔蒸馏将其中的四氯化硅等低沸点物蒸馏除去。气化的四氯化钛通入铜屑"},
		{"正确:起点作者", "钛宇星光阁是起点中文网作者，作品《最终档案馆》"},
	}
	qe, err := adapter.GetEmbedding(query)
	if err != nil {
		t.Fatalf("查询嵌入失败: %v", err)
	}
	t.Logf("查询: %q 嵌入维度 %d", query, len(qe))
	for _, c := range candidates {
		de, err := adapter.GetEmbedding(c.text)
		if err != nil {
			t.Logf("  [%s] 嵌入失败: %v", c.label, err)
			continue
		}
		sim := cosine(qe, de)
		t.Logf("  [%s] 相似度=%.4f  (阈值0.35→%s)", c.label, sim, pass(sim))
	}
}

func cosine(a, b []float64) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func pass(s float64) string {
	if s >= 0.35 {
		return "放行"
	}
	return "过滤"
}

var _ = fmt.Sprint
