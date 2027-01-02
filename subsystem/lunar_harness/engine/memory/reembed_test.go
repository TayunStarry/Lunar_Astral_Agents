package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// fakeEmbedding 注入进程内先验路由嵌入，返回固定向量并记录收到的文本。
func fakeEmbedding(t *testing.T, inputs *[]string) {
	t.Helper()
	agentbase.SetNativePriorInvoke(func(_ context.Context, reqJSON string) (string, error) {
		var req struct {
			Input struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
			return "", err
		}
		*inputs = append(*inputs, req.Input.Text)
		raw, _ := json.Marshal(map[string]any{
			"ok":     true,
			"type":   "embed",
			"result": map[string]any{"embedding": []float64{1, 2, 3}},
		})
		return string(raw), nil
	})
	t.Cleanup(func() { agentbase.SetNativePriorInvoke(nil) })
}

// TestEnsureEmbeddingFreshRepairsOnlyMissing 标记匹配时只补缺向量的个别记录，
// 不能因为一条缺向量就把整库重算一遍（这正是重启卡住的根因）。
func TestEnsureEmbeddingFreshRepairsOnlyMissing(t *testing.T) {
	var inputs []string
	fakeEmbedding(t, &inputs)

	dir := t.TempDir()
	d := newStore(dir)
	d.records = map[string][]Record{
		"alpha": {{ID: "a1", Content: "缺向量记录", Timestamp: 1}},
		"beta":  {{ID: "b1", Content: "已有向量记录", Timestamp: 2, Embedding: []float32{9, 8, 7}}},
	}
	d.initialized = true
	if err := writeEmbeddingMarker(dir, embeddingMarker{
		Model: currentEmbeddingModel(), ImageVersion: imageEmbeddingVersion, UpdatedAt: nowUnix(), RecordCount: 1,
	}); err != nil {
		t.Fatalf("写入向量标记失败: %v", err)
	}

	report, rebuilt, err := d.EnsureEmbeddingFresh(context.Background())
	if err != nil {
		t.Fatalf("补全缺失向量失败: %v", err)
	}
	if !rebuilt {
		t.Fatal("存在缺向量记录时应触发补全")
	}
	if report.Total != 1 || report.Updated != 1 {
		t.Fatalf("只应补 1 条记录，实际 Total=%d Updated=%d", report.Total, report.Updated)
	}
	if len(inputs) != 1 || inputs[0] != "缺向量记录" {
		t.Fatalf("嵌入请求应只包含缺向量记录，实际 %v", inputs)
	}
	if len(d.records["alpha"][0].Embedding) == 0 {
		t.Fatal("缺向量记录补全后仍没有向量")
	}
	if got := d.records["beta"][0].Embedding; len(got) != 3 || got[0] != 9 {
		t.Fatalf("已有向量不应被改写，实际 %v", got)
	}
}

// TestEnsureEmbeddingFreshMigratesImageVectors 旧标记缺少图片向量版本时，
// 只重算图片条目向量，不重算文本条目；完成后写回新标记，二次校验不再触发。
func TestEnsureEmbeddingFreshMigratesImageVectors(t *testing.T) {
	oldLocal := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldLocal })

	var textCalls []string
	var imageSizes []int
	agentbase.SetNativePriorInvoke(func(_ context.Context, reqJSON string) (string, error) {
		var req struct {
			Input struct {
				Text        string `json:"text"`
				ImageBase64 string `json:"image_base64"`
			} `json:"input"`
			Params struct {
				Modality string `json:"modality"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
			return "", err
		}
		vec := []float64{9, 9, 9}
		if req.Params.Modality == "image" {
			raw, err := base64.StdEncoding.DecodeString(req.Input.ImageBase64)
			if err != nil {
				return "", err
			}
			imageSizes = append(imageSizes, len(raw))
			vec = []float64{float64(len(raw)), 0, 0}
		} else {
			textCalls = append(textCalls, req.Input.Text)
		}
		raw, _ := json.Marshal(map[string]any{
			"ok":     true,
			"type":   "embed",
			"result": map[string]any{"embedding": vec},
		})
		return string(raw), nil
	})
	t.Cleanup(func() { agentbase.SetNativePriorInvoke(nil) })

	imageDir := filepath.Join(config.LocalDir, filepath.FromSlash(EmojiFolderRel))
	if err := os.MkdirAll(imageDir, 0755); err != nil {
		t.Fatalf("创建图片目录失败: %v", err)
	}
	imageBytes := []byte{0x89, 0x50, 0x4e, 0x47, 7, 8, 9}
	if err := os.WriteFile(filepath.Join(imageDir, "sticker.png"), imageBytes, 0644); err != nil {
		t.Fatalf("写入表情包图片失败: %v", err)
	}

	dir := t.TempDir()
	d := newStore(dir)
	d.records = map[string][]Record{
		"alpha":        {{ID: "t1", Content: "旧文本", Timestamp: 1, Embedding: []float32{1, 1, 1}}},
		EmojiPartition: {{ID: "e1", URL: "/file/read/" + EmojiFolderRel + "/sticker.png", Timestamp: 2, Embedding: []float32{2, 2, 2}}},
	}
	d.initialized = true
	if err := writeEmbeddingMarker(dir, embeddingMarker{
		Model: currentEmbeddingModel(), UpdatedAt: nowUnix(), RecordCount: 2,
	}); err != nil {
		t.Fatalf("写入旧向量标记失败: %v", err)
	}

	report, rebuilt, err := d.EnsureEmbeddingFresh(context.Background())
	if err != nil {
		t.Fatalf("图片向量迁移失败: %v", err)
	}
	if !rebuilt {
		t.Fatal("图片向量版本变化时应触发重建")
	}
	if len(textCalls) != 0 {
		t.Fatalf("图片向量迁移不应重算文本记录，实际 %v", textCalls)
	}
	if len(imageSizes) != 1 || imageSizes[0] != len(imageBytes) {
		t.Fatalf("应只嵌入 1 张图片本体，实际 %v", imageSizes)
	}
	if report.Total != 1 || report.Updated != 1 {
		t.Fatalf("统计不符: %+v", report)
	}
	gotImage := d.records[EmojiPartition][0]
	if len(gotImage.Embedding) != 3 || gotImage.Embedding[0] != float32(len(imageBytes)) {
		t.Fatalf("图片记录应更新为图片嵌入向量，实得 %v", gotImage.Embedding)
	}
	if gotText := d.records["alpha"][0].Embedding; len(gotText) != 3 || gotText[0] != 1 {
		t.Fatalf("文本记录向量不应被改写，实得 %v", gotText)
	}
	marker, ok := readEmbeddingMarker(dir)
	if !ok || marker.ImageVersion != imageEmbeddingVersion || marker.Model != currentEmbeddingModel() {
		t.Fatalf("标记应写回图片向量化版本，实得 %+v ok=%v", marker, ok)
	}

	_, rebuiltAgain, err := d.EnsureEmbeddingFresh(context.Background())
	if err != nil {
		t.Fatalf("二次校验失败: %v", err)
	}
	if rebuiltAgain || len(imageSizes) != 1 || len(textCalls) != 0 {
		t.Fatalf("标记匹配后不应再次重建: rebuilt=%v images=%v texts=%v", rebuiltAgain, imageSizes, textCalls)
	}
}

// TestEmbeddingMarkerSkipsRebuild 标记匹配且无缺向量时不得发起嵌入请求：
// 向量重建只由后台校验按需触发，服务启动不能被嵌入服务拖住。
func TestEmbeddingMarkerSkipsRebuild(t *testing.T) {
	var inputs []string
	fakeEmbedding(t, &inputs)

	dir := t.TempDir()
	if err := writeEmbeddingMarker(dir, embeddingMarker{
		Model: currentEmbeddingModel(), ImageVersion: imageEmbeddingVersion, RecordCount: 0,
	}); err != nil {
		t.Fatalf("写入向量标记失败: %v", err)
	}

	d := newStore(dir)
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	_, rebuilt, err := d.EnsureEmbeddingFresh(context.Background())
	if err != nil {
		t.Fatalf("向量校验失败: %v", err)
	}
	if rebuilt {
		t.Fatal("标记已匹配且无缺向量时不应重建")
	}
	if len(inputs) != 0 {
		t.Fatalf("向量校验不应发起嵌入请求，实际收到 %d 条文本", len(inputs))
	}
}
