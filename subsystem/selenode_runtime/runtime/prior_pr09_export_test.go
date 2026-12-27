package runtime

// prior_pr09_export_test.go 导出与运行时完全同口径的 PR09 表情包特征：
// - 64 张表情包的运行时原始视觉向量（core+vision 量化主干，token hidden，未过对齐器）
// - 368 个唯一查询的运行时文本嵌入（裸查询 + Instruct 前缀两套）
// 需要 HT_PRIOR_EXPORT_RUNTIME_FEATURES=1；输出 impression_exp/meme_features_runtime.json。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPriorPR09ExportRuntimeFeatures(t *testing.T) {
	if os.Getenv("HT_PRIOR_EXPORT_RUNTIME_FEATURES") != "1" {
		t.Skip("未设置 HT_PRIOR_EXPORT_RUNTIME_FEATURES=1")
	}
	root := `D:\Lunar_Astral_Agents`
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
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"), filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()
	expDir := filepath.Join(root, "environment/training/projects/priori_routing/rebuild/impression_exp")
	var meta struct {
		Names   []string `json:"names"`
		Queries []string `json:"queries"`
	}
	rawMeta, err := os.ReadFile(filepath.Join(expDir, "meme_features.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta.Names) != 64 || len(meta.Queries) == 0 {
		t.Fatalf("meme_features.json 内容异常: names=%d queries=%d", len(meta.Names), len(meta.Queries))
	}

	mimeOf := func(name string) string {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".webp":
			return "image/webp"
		case ".gif":
			return "image/gif"
		case ".jpg", ".jpeg":
			return "image/jpeg"
		case ".png":
			return "image/png"
		}
		return "image/png"
	}
	decodeHidden := func(raw string, width int) ([]float64, error) {
		var out struct {
			B64   string `json:"token_hidden_b64"`
			Width int    `json:"token_hidden_width"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, err
		}
		if out.B64 == "" || out.Width != width {
			return nil, fmt.Errorf("token_hidden 异常 width=%d", out.Width)
		}
		data, err := base64.StdEncoding.DecodeString(out.B64)
		if err != nil {
			return nil, err
		}
		vec := make([]float64, width)
		var norm2 float64
		for i := 0; i < width; i++ {
			bits := uint32(data[i*4]) | uint32(data[i*4+1])<<8 | uint32(data[i*4+2])<<16 | uint32(data[i*4+3])<<24
			f := float64(math.Float32frombits(bits))
			vec[i] = f
			norm2 += f * f
		}
		if norm2 > 0 {
			inv := 1 / math.Sqrt(norm2)
			for i := range vec {
				vec[i] *= inv
			}
		}
		return vec, nil
	}

	rawVecs := make([][]float64, 0, len(meta.Names))
	for idx, name := range meta.Names {
		data, err := os.ReadFile(filepath.Join(root, "local_data/multimedia/memory", name))
		if err != nil {
			t.Fatalf("读取 %s: %v", name, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"messages": []any{map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "描述这张图片"},
					map[string]any{"type": "image_url", "image_url": map[string]any{
						"url": "data:" + mimeOf(name) + ";base64," + base64.StdEncoding.EncodeToString(data),
					}},
				},
			}},
			"thinking":       false,
			"max_tokens":     1,
			"temperature":    0.0,
			"top_p":          1.0,
			"top_k":          1,
			"repeat_penalty": 1.0,
			"return_token_hidden": true,
		})
		raw, err := Chat("default_tool", string(payload), nil)
		if err != nil {
			t.Fatalf("图片 %s 运行时视觉特征失败: %v", name, err)
		}
		vec, err := decodeHidden(raw, 1024)
		if err != nil {
			t.Fatalf("图片 %s 解析失败: %v", name, err)
		}
		rawVecs = append(rawVecs, vec)
		if (idx+1)%8 == 0 {
			t.Logf("runtime raw vision %d/%d", idx+1, len(meta.Names))
		}
	}

	embedBatch := func(texts []string) [][]float64 {
		payload, _ := json.Marshal(map[string]any{
			"type":   "embed",
			"input":  map[string]any{"texts": texts},
			"params": map[string]any{"modality": "text", "normalize": true},
		})
		raw, err := PriorInvoke(t.Context(), string(payload))
		if err != nil {
			t.Fatalf("文本批量嵌入失败: %v", err)
		}
		var env struct {
			OK     bool `json:"ok"`
			Result struct {
				Embeddings [][]float64 `json:"embeddings"`
			} `json:"result"`
			Error any `json:"error"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil || !env.OK || len(env.Result.Embeddings) != len(texts) {
			t.Fatalf("文本批量嵌入异常 err=%v raw=%.300s", err, raw)
		}
		return env.Result.Embeddings
	}
	qPlain := embedBatch(meta.Queries)

	out := map[string]any{
		"names":    meta.Names,
		"queries":  meta.Queries,
		"raw_vecs": rawVecs,
		"q_plain":  qPlain,
	}
	rawOut, _ := json.Marshal(out)
	outPath := filepath.Join(expDir, "meme_features_runtime.json")
	if err := os.WriteFile(outPath, rawOut, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("exported runtime features: %s (%d bytes)", outPath, len(rawOut))
}