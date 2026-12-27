package runtime

// prior_pr09_test.go PR09（Lunar-UniTool）真实模型验收：
// 显式五项能力、无自动路由/Engram、批量图文嵌入、向量反向理解、混合输入忽略向量字段。
// 需要 HT_PRIOR_PR09=1 与已部署的 PR09 单文件模型。

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func pr09Cosine(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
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

func TestPriorPR09Integration(t *testing.T) {
	if os.Getenv("HT_PRIOR_PR09") != "1" {
		t.Skip("未设置 HT_PRIOR_PR09=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(root, "subsystem/lunar_build/out/next"),
		filepath.Join(root, "subsystem/lunar_build/out/kernel/bin"),
		filepath.Join(root, "local_data/engine"),
	} {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()
	if !PriorEnabled() {
		t.Fatal("未启用 default_tool")
	}

	call := func(payload map[string]any) map[string]any {
		raw, _ := json.Marshal(payload)
		out, err := PriorInvoke(t.Context(), string(raw))
		if err != nil {
			t.Fatalf("PriorInvoke 错误: %v raw=%s", err, out)
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("响应非 JSON: %v raw=%s", err, out)
		}
		return env
	}

	// 1) 多段文本批量嵌入
	texts := []string{"南京的秋天很适合散步", "今天中午吃什么"}
	env := call(map[string]any{"type": "embed", "input": map[string]any{"texts": texts}, "params": map[string]any{"modality": "text"}})
	if env["ok"] != true {
		t.Fatalf("文本批量嵌入失败: %v", env)
	}
	res := env["result"].(map[string]any)
	embRaw := res["embeddings"].([]any)
	if len(embRaw) != 2 {
		t.Fatalf("应返回 2 条嵌入，实得 %d", len(embRaw))
	}
	textVecs := make([][]float64, 2)
	for i, item := range embRaw {
		arr := item.([]any)
		v := make([]float64, len(arr))
		for j, x := range arr {
			v[j] = x.(float64)
		}
		if len(v) != 1024 {
			t.Fatalf("文本嵌入维度=%d，期望 1024", len(v))
		}
		textVecs[i] = v
	}
	t.Logf("texts_embed dim=%v cos(0,1)=%.4f", res["dim"], pr09Cosine(textVecs[0], textVecs[1]))

	// 2) 混合输入（文本 + 向量字段）应忽略向量字段
	envMix := call(map[string]any{
		"type":  "embed",
		"input": map[string]any{"texts": texts, "embedding": textVecs[0], "embeddings": textVecs},
		"params": map[string]any{"modality": "text"},
	})
	if envMix["ok"] != true {
		t.Fatalf("混合输入 embed 失败: %v", envMix)
	}
	mixEmb := envMix["result"].(map[string]any)["embeddings"].([]any)
	if len(mixEmb) != 2 {
		t.Fatalf("混合输入应只处理 2 段文本，实得 %d", len(mixEmb))
	}
	first := mixEmb[0].([]any)
	same := true
	for j := range first {
		if math.Abs(first[j].(float64)-textVecs[0][j]) > 1e-6 {
			same = false
			break
		}
	}
	if !same {
		t.Fatal("混合输入输出与纯文本嵌入不一致，向量字段未被忽略或结果不确定")
	}
	t.Log("mixed_embed_vectors_ignored=true")

	// 3) 图片嵌入经 PR09 对齐器，查询文本应 >= 0.35
	imagePath := filepath.Join(root, "local_data/multimedia/memory/9198d839b692d751.webp")
	imgBytes, err := os.ReadFile(imagePath)
	if err != nil {
		t.Fatalf("读取测试图片失败: %v", err)
	}
	envImg := call(map[string]any{
		"type":  "embed",
		"input": map[string]any{"image_base64": base64.StdEncoding.EncodeToString(imgBytes), "image_mime": "image/webp"},
		"params": map[string]any{"modality": "image"},
	})
	if envImg["ok"] != true {
		t.Fatalf("图片嵌入失败: %v", envImg)
	}
	imgArr := envImg["result"].(map[string]any)["embedding"].([]any)
	imgVec := make([]float64, len(imgArr))
	for j, x := range imgArr {
		imgVec[j] = x.(float64)
	}
	query := "吃饭"
	envQ := call(map[string]any{"type": "embed", "input": map[string]any{"text": query}, "params": map[string]any{"modality": "text"}})
	qArr := envQ["result"].(map[string]any)["embedding"].([]any)
	qVec := make([]float64, len(qArr))
	for j, x := range qArr {
		qVec[j] = x.(float64)
	}
	sim := pr09Cosine(imgVec, qVec)
	t.Logf("image_text_sim(%s, %s)=%.4f", filepath.Base(imagePath), query, sim)
	if dumpPath := os.Getenv("HT_PRIOR_DUMP"); dumpPath != "" {
		dump, _ := json.Marshal(map[string]any{"image_file": filepath.Base(imagePath), "image_vec": imgVec, "query": query, "query_vec": qVec, "text_vecs": textVecs})
		_ = os.WriteFile(dumpPath, dump, 0o644)
	}
	if sim < 0.35 {
		t.Fatalf("图片-查询余弦 %.4f 低于 MinSimilarity 0.35", sim)
	}

	// 4) 嵌入向量集合反向理解
	envRev := call(map[string]any{
		"type":  "reverse",
		"input": map[string]any{"embeddings": [][]float64{textVecs[0], textVecs[1]}},
	})
	if envRev["ok"] != true {
		t.Fatalf("reverse 失败: %v", envRev)
	}
	rev := envRev["result"].(map[string]any)
	imp, _ := rev["impression"].(string)
	if imp == "" || rev["vector_count"].(float64) != 2 {
		t.Fatalf("reverse 结果异常: %v", rev)
	}
	t.Logf("reverse impression=%q soft_tokens=%v", imp, rev["soft_tokens"])

	// 5) 自动路由与 n-gram 必须被拒绝
	envAuto := call(map[string]any{"type": "auto", "input": map[string]any{"text": "帮我转写"}})
	if envAuto["ok"] != false {
		t.Fatalf("auto 应被拒绝: %v", envAuto)
	}
	t.Logf("auto_rejected code=%v", envAuto["error"].(map[string]any)["code"])
	envNgram := call(map[string]any{"type": "abstract", "input": map[string]any{"texts": []string{"测试"}}, "options": map[string]any{"ngram": true}})
	if envNgram["ok"] != false {
		t.Fatalf("ngram 选项应被拒绝: %v", envNgram)
	}
	t.Logf("ngram_rejected code=%v", envNgram["error"].(map[string]any)["code"])
}