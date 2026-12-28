package runtime

// prior_pr11_test.go Lunar-QuadCore（PR11）全能力真实模型联调：
//   - embed：多段文本 / 图片 / GIF 多帧 / 混合输入向量清洗
//   - reverse：逐向量独立输出（含文本向量与图像向量）
//   - asr：直接转写与 spleeter 前置
//   - spleeter：显式人声提取
//   - 明确拒绝已移除能力（abstract/route/auto 等）
// 需要 HT_PRIOR_PR11=1，且 models.yaml 的 default_tool 指向 Lunar-QuadCore-0.8b.gguf。

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pr11Setup(t *testing.T) func(map[string]any) map[string]any {
	t.Helper()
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
	t.Cleanup(Shutdown)
	return func(payload map[string]any) map[string]any {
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
}

func asVecList(v any) [][]float64 {
	items, _ := v.([]any)
	out := make([][]float64, 0, len(items))
	for _, it := range items {
		row, _ := it.([]any)
		vec := make([]float64, 0, len(row))
		for _, x := range row {
			f, _ := x.(float64)
			vec = append(vec, f)
		}
		out = append(out, vec)
	}
	return out
}

func oneVec(v any) []float64 {
	row, _ := v.([]any)
	out := make([]float64, 0, len(row))
	for _, x := range row {
		f, _ := x.(float64)
		out = append(out, f)
	}
	return out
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
	return dot / math.Sqrt(na*nb)
}

func norm(a []float64) float64 {
	var s float64
	for _, x := range a {
		s += x * x
	}
	return math.Sqrt(s)
}

func TestPriorPR11AllCapabilities(t *testing.T) {
	if os.Getenv("HT_PRIOR_PR11") != "1" {
		t.Skip("未设置 HT_PRIOR_PR11=1")
	}
	call := pr11Setup(t)
	root := repoRoot(t)

	// 1) 多段文本嵌入：统一 1024 维、L2 归一化、语义近邻区分。
	texts := []string{
		"一只橘猫趴在窗台上晒太阳",
		"橘色的小猫在窗边晒着暖阳",
		"量子计算机的低温制冷系统需要液氦",
	}
	envText := call(map[string]any{"type": "embed", "input": map[string]any{"texts": texts}})
	if envText["ok"] != true {
		t.Fatalf("文本嵌入失败: %v", envText)
	}
	tr := envText["result"].(map[string]any)
	textVecs := asVecList(tr["embeddings"])
	if len(textVecs) != 3 || len(textVecs[0]) != 1024 {
		t.Fatalf("文本嵌入形状错误: count=%d dim=%v", len(textVecs), len(textVecs[0]))
	}
	for i, v := range textVecs {
		if math.Abs(norm(v)-1.0) > 1e-3 {
			t.Fatalf("文本向量 %d 未 L2 归一化: norm=%f", i, norm(v))
		}
	}
	simNear := cosine(textVecs[0], textVecs[1])
	simFar := cosine(textVecs[0], textVecs[2])
	if simNear <= simFar+0.15 {
		t.Fatalf("文本语义区分不足: near=%f far=%f", simNear, simFar)
	}
	t.Logf("text embed count=%d dim=%d near_cos=%f far_cos=%f", len(textVecs), len(textVecs[0]), simNear, simFar)

	// 2) 单张图片嵌入。
	imgBytes, err := os.ReadFile(filepath.Join(root, "local_data/multimedia/memory/1426cba40a4990f6.webp"))
	if err != nil {
		t.Fatal(err)
	}
	envImg := call(map[string]any{"type": "embed", "input": map[string]any{
		"image_base64": base64.StdEncoding.EncodeToString(imgBytes),
		"image_mime":   "image/webp",
	}})
	if envImg["ok"] != true {
		t.Fatalf("图片嵌入失败: %v", envImg)
	}
	ir := envImg["result"].(map[string]any)
	imgVec := oneVec(ir["embedding"])
	if len(imgVec) != 1024 || math.Abs(norm(imgVec)-1.0) > 1e-3 {
		t.Fatalf("图片嵌入形状/归一化错误: len=%d norm=%f", len(imgVec), norm(imgVec))
	}
	t.Logf("image embed dim=%d frames=%v", len(imgVec), ir["frames"])

	// 3) GIF 多帧嵌入。
	gifBytes, err := os.ReadFile(filepath.Join(root, "local_data/multimedia/memory/0169a350e77e35c5.gif"))
	if err != nil {
		t.Fatal(err)
	}
	envGif := call(map[string]any{"type": "embed", "input": map[string]any{
		"image_base64": base64.StdEncoding.EncodeToString(gifBytes),
		"image_mime":   "image/gif",
	}})
	if envGif["ok"] != true {
		t.Fatalf("GIF 嵌入失败: %v", envGif)
	}
	gr := envGif["result"].(map[string]any)
	gifVecs := asVecList(gr["embeddings"])
	if len(gifVecs) < 2 {
		t.Fatalf("GIF 应展开多帧: got=%d", len(gifVecs))
	}
	for i, v := range gifVecs {
		if len(v) != 1024 {
			t.Fatalf("GIF 第 %d 帧维度错误: %d", i, len(v))
		}
	}
	t.Logf("gif embed frames=%d dim=%d", len(gifVecs), len(gifVecs[0]))

	// 4) 混合输入：同时给文本/图片与向量字段，向量部分被忽略。
	envMixed := call(map[string]any{"type": "embed", "input": map[string]any{
		"text":         texts[0],
		"embedding":    imgVec,
		"embeddings":   [][]float64{imgVec},
		"vector":       textVecs[0],
		"vectors":      [][]float64{textVecs[0], textVecs[1]},
		"image_base64": base64.StdEncoding.EncodeToString(imgBytes),
		"image_mime":   "image/webp",
	}})
	if envMixed["ok"] != true {
		t.Fatalf("混合输入嵌入失败: %v", envMixed)
	}
	mr := envMixed["result"].(map[string]any)
	mixedVecs := asVecList(mr["embeddings"])
	if len(mixedVecs) != 2 {
		t.Fatalf("混合输入应只输出 1 文本 + 1 图片共 2 个向量，实得 %d: %v", len(mixedVecs), mr)
	}
	ignored, _ := mr["ignored_vector_inputs"].(float64)
	if ignored < 3 {
		t.Fatalf("混合输入向量清洗计数异常: %v", mr["ignored_vector_inputs"])
	}
	t.Logf("mixed embed count=%d ignored_vector_inputs=%v modalities=%v", len(mixedVecs), ignored, mr["modalities"])

	// 5) 逐向量反向理解：输入 3 个文本向量 + 1 个图像向量，逐个输出印象。
	reverseVectors := [][]float64{textVecs[0], textVecs[1], textVecs[2], imgVec}
	envRev := call(map[string]any{"type": "reverse", "input": map[string]any{
		"embeddings": reverseVectors,
	}, "params": map[string]any{"modality": "auto"}})
	if envRev["ok"] != true {
		t.Fatalf("逐向量反向失败: %v", envRev)
	}
	rr := envRev["result"].(map[string]any)
	results, _ := rr["results"].([]any)
	if len(results) != len(reverseVectors) {
		t.Fatalf("反向结果数 %d != 输入向量数 %d", len(results), len(reverseVectors))
	}
	for i, raw := range results {
		item, _ := raw.(map[string]any)
		imp, _ := item["impression"].(string)
		if strings.TrimSpace(imp) == "" {
			t.Fatalf("第 %d 个向量印象为空: %v", i, item)
		}
		idx, _ := item["index"].(float64)
		if int(idx) != i {
			t.Fatalf("结果 index=%v want=%d", item["index"], i)
		}
		t.Logf("reverse[%d] modality=%v concepts=%v impression=%q", i, item["modality"], item["concepts"], imp)
	}

	// 6) 已移除能力必须拒绝（无自动路由/abstract/旧 reverse）。
	for _, typ := range []string{"auto", "abstract", "route", "engram", "chat"} {
		raw, _ := json.Marshal(map[string]any{"type": typ, "input": map[string]any{"text": "hi"}})
		out, _ := PriorInvoke(t.Context(), string(raw))
		var env map[string]any
		if err := json.Unmarshal([]byte(out), &env); err == nil && env["ok"] == true {
			t.Fatalf("已移除能力 %q 未被拒绝: %s", typ, out)
		}
	}

	// 7) ASR 直接转写、spleeter、ASR+spleeter 前置。
	wavAbs, _ := filepath.Abs(filepath.Join(root, "local_data/multimedia/tts-104657ad89db9a11708cb8e7c710ad70190a3253de7bc751ace188a899415417.wav"))
	envASR := call(map[string]any{"type": "asr", "input": map[string]any{"wav_path": wavAbs}})
	if envASR["ok"] != true {
		t.Fatalf("asr 失败: %v", envASR)
	}
	asrText, _ := envASR["result"].(map[string]any)["text"].(string)
	if strings.TrimSpace(asrText) == "" {
		t.Fatalf("asr 返回空文本: %v", envASR)
	}
	t.Logf("asr text=%q", asrText)

	envSep := call(map[string]any{"type": "spleeter", "input": map[string]any{"wav_path": wavAbs}})
	if envSep["ok"] != true {
		t.Fatalf("spleeter 失败: %v", envSep)
	}
	sepRes := envSep["result"].(map[string]any)
	vocalsPath, _ := sepRes["vocals_path"].(string)
	if st, err := os.Stat(vocalsPath); err != nil || st.Size() == 0 {
		t.Fatalf("spleeter 输出文件无效: %s err=%v", vocalsPath, err)
	}
	t.Logf("spleeter vocals_path=%s", vocalsPath)

	envVoc := call(map[string]any{"type": "asr", "input": map[string]any{"wav_path": wavAbs}, "params": map[string]any{"vocals_only": true}})
	if envVoc["ok"] != true {
		t.Fatalf("asr vocals_only 失败: %v", envVoc)
	}
	vocText, _ := envVoc["result"].(map[string]any)["text"].(string)
	if strings.TrimSpace(vocText) == "" {
		t.Fatalf("asr vocals_only 返回空文本: %v", envVoc)
	}
	t.Logf("asr vocals_only text=%q", vocText)
}

type pr11EvalMember struct {
	ID         string    `json:"id"`
	Text       string    `json:"text,omitempty"`
	Reference  string    `json:"reference"`
	Vector     []float64 `json:"vector,omitempty"`
	Impression string    `json:"impression,omitempty"`
	Concepts   []string  `json:"concepts,omitempty"`
	Modality   string    `json:"modality,omitempty"`
	MemoryRef  string    `json:"memory_ref,omitempty"`
	MemorySim  float64   `json:"memory_similarity,omitempty"`
}

type pr11EvalSingle struct {
	ID         string    `json:"id"`
	Modality   string    `json:"modality"`
	Text       string    `json:"text,omitempty"`
	ImagePath  string    `json:"image_path,omitempty"`
	Reference  string    `json:"reference"`
	Vector     []float64 `json:"vector,omitempty"`
	Impression string    `json:"impression,omitempty"`
	Concepts   []string  `json:"concepts,omitempty"`
	MemoryRef  string    `json:"memory_ref,omitempty"`
	MemorySim  float64   `json:"memory_similarity,omitempty"`
}

type pr11EvalGroup struct {
	ID      string           `json:"id"`
	Kind    string           `json:"kind"`
	Members []pr11EvalMember `json:"members"`
}

func pr11ImageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

// TestPriorPR11ReverseEval 在真实引擎上批量跑单向量与多向量组反向，供 Python 侧与 PR10 融合反向对照。
func TestPriorPR11ReverseEval(t *testing.T) {
	inPath := os.Getenv("HT_PRIOR_PR11_EVAL_IN")
	outPath := os.Getenv("HT_PRIOR_PR11_EVAL_OUT")
	if os.Getenv("HT_PRIOR_PR11_EVAL") != "1" || inPath == "" || outPath == "" {
		t.Skip("未设置 HT_PRIOR_PR11_EVAL=1 / HT_PRIOR_PR11_EVAL_IN / HT_PRIOR_PR11_EVAL_OUT")
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Singles []pr11EvalSingle `json:"singles"`
		Groups  []pr11EvalGroup  `json:"groups"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	call := pr11Setup(t)

	// 1) 文本嵌入：单样本与分组成员去重后批量请求。
	textIndex := map[string]int{}
	var texts []string
	addText := func(s string) int {
		if i, ok := textIndex[s]; ok {
			return i
		}
		i := len(texts)
		textIndex[s] = i
		texts = append(texts, s)
		return i
	}
	for i := range in.Singles {
		if in.Singles[i].Modality == "text" {
			addText(in.Singles[i].Text)
		}
	}
	for gi := range in.Groups {
		for mi := range in.Groups[gi].Members {
			addText(in.Groups[gi].Members[mi].Text)
		}
	}
	envText := call(map[string]any{"type": "embed", "input": map[string]any{"texts": texts}, "params": map[string]any{"modality": "text"}})
	if envText["ok"] != true {
		t.Fatalf("文本批量嵌入失败: %v", envText)
	}
	textVecs := asVecList(envText["result"].(map[string]any)["embeddings"])
	if len(textVecs) != len(texts) {
		t.Fatalf("文本嵌入数量 %d != %d", len(textVecs), len(texts))
	}
	for i := range in.Singles {
		s := &in.Singles[i]
		if s.Modality == "text" {
			s.Vector = textVecs[textIndex[s.Text]]
			continue
		}
		imgBytes, err := os.ReadFile(s.ImagePath)
		if err != nil {
			t.Fatalf("读取图片 %s: %v", s.ImagePath, err)
		}
		envImg := call(map[string]any{"type": "embed", "input": map[string]any{
			"image_base64": base64.StdEncoding.EncodeToString(imgBytes),
			"image_mime":   pr11ImageMime(s.ImagePath),
		}, "params": map[string]any{"modality": "image"}})
		if envImg["ok"] != true {
			t.Fatalf("图片嵌入 %s 失败: %v", s.ID, envImg)
		}
		s.Vector = oneVec(envImg["result"].(map[string]any)["embedding"])
	}
	// 2) 分组文本向量复用同一批文本嵌入。
	for gi := range in.Groups {
		for mi := range in.Groups[gi].Members {
			m := &in.Groups[gi].Members[mi]
			m.Vector = textVecs[textIndex[m.Text]]
			m.Modality = "text"
		}
	}

	// 3) 批量逐向量反向：文本一次、图像一次，按 modalities 拆结果。
	type reverseJob struct {
		vec []float64
		set func(item map[string]any)
	}
	jobs := []reverseJob{}
	for i := range in.Singles {
		s := &in.Singles[i]
		jobs = append(jobs, reverseJob{vec: s.Vector, set: func(item map[string]any) {
			s.Impression, _ = item["impression"].(string)
			s.Concepts = anyStrings(item["concepts"])
			s.MemoryRef, _ = item["memory_ref"].(string)
			s.MemorySim, _ = item["memory_similarity"].(float64)
		}})
	}
	for gi := range in.Groups {
		for mi := range in.Groups[gi].Members {
			m := &in.Groups[gi].Members[mi]
			jobs = append(jobs, reverseJob{vec: m.Vector, set: func(item map[string]any) {
				m.Impression, _ = item["impression"].(string)
				m.Concepts = anyStrings(item["concepts"])
				m.MemoryRef, _ = item["memory_ref"].(string)
				m.MemorySim, _ = item["memory_similarity"].(float64)
			}})
		}
	}
	runReverse := func(modality string, selected []reverseJob) {
		if len(selected) == 0 {
			return
		}
		vecs := make([][]float64, 0, len(selected))
		for _, j := range selected {
			vecs = append(vecs, j.vec)
		}
		env := call(map[string]any{"type": "reverse", "input": map[string]any{"vectors": vecs}, "params": map[string]any{"modality": modality}})
		if env["ok"] != true {
			t.Fatalf("反向 %s 失败: %v", modality, env)
		}
		results, _ := env["result"].(map[string]any)["results"].([]any)
		if len(results) != len(selected) {
			t.Fatalf("反向 %s 结果数 %d != %d", modality, len(results), len(selected))
		}
		for i, res := range results {
			item, _ := res.(map[string]any)
			selected[i].set(item)
		}
	}
	var textJobs, imageJobs []reverseJob
	for i := range in.Singles {
		if in.Singles[i].Modality == "text" {
			textJobs = append(textJobs, jobs[i])
		} else {
			imageJobs = append(imageJobs, jobs[i])
		}
	}
	offset := len(in.Singles)
	for gi := range in.Groups {
		for range in.Groups[gi].Members {
			textJobs = append(textJobs, jobs[offset])
			offset++
		}
	}
	runReverse("text", textJobs)
	runReverse("image", imageJobs)
	if out, err := json.MarshalIndent(in, "", "  "); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(outPath, out, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: singles=%d groups=%d", outPath, len(in.Singles), len(in.Groups))
}

func anyStrings(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
