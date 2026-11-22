package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// fakeEmbeddingServer 返回固定向量，并记录收到的文本条数。
func fakeEmbeddingServer(t *testing.T, inputs *[]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req embeddingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("解析嵌入请求失败: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		*inputs = append(*inputs, req.Input...)
		type item struct {
			Embedding []float32 `json:"embedding"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{}
		for range req.Input {
			resp.Data = append(resp.Data, item{Embedding: []float32{1, 2, 3}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestEnsureEmbeddingFreshRepairsOnlyMissing 标记匹配时只补缺向量的个别记录，
// 不能因为一条缺向量就把整库重算一遍（这正是重启卡住的根因）。
func TestEnsureEmbeddingFreshRepairsOnlyMissing(t *testing.T) {
	var inputs []string
	server := fakeEmbeddingServer(t, &inputs)
	oldURL, oldModel := config.AgentEmbeddingURL, config.AgentEmbeddingModel
	config.AgentEmbeddingURL, config.AgentEmbeddingModel = server.URL, "text_embedding"
	t.Cleanup(func() {
		config.AgentEmbeddingURL, config.AgentEmbeddingModel = oldURL, oldModel
	})

	dir := t.TempDir()
	d := newStore(dir)
	d.records = map[string][]Record{
		"alpha": {{ID: "a1", Content: "缺向量记录", Timestamp: 1}},
		"beta":  {{ID: "b1", Content: "已有向量记录", Timestamp: 2, Embedding: []float32{9, 8, 7}}},
	}
	d.initialized = true
	d.httpClient = server.Client()
	if err := writeEmbeddingMarker(dir, embeddingMarker{
		Model: currentEmbeddingModel(), UpdatedAt: nowUnix(), RecordCount: 1,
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

// TestMigrateLegacyDoesNotRebuildEmbeddings 启动布局迁移不得发起嵌入请求：
// 向量重建已移到后台，服务启动不能被嵌入服务拖住。
func TestMigrateLegacyDoesNotRebuildEmbeddings(t *testing.T) {
	var inputs []string
	server := fakeEmbeddingServer(t, &inputs)
	oldURL := config.AgentEmbeddingURL
	config.AgentEmbeddingURL = server.URL
	t.Cleanup(func() { config.AgentEmbeddingURL = oldURL })

	dir := t.TempDir()
	if err := writeLayoutMarker(dir, layoutMarker{
		Version: layoutVersion, Partitions: []string{"alpha"}, RecordCount: 0,
	}); err != nil {
		t.Fatalf("写入布局标记失败: %v", err)
	}

	d := newStore(dir)
	report, err := d.MigrateLegacy()
	if err != nil {
		t.Fatalf("布局迁移失败: %v", err)
	}
	if !report.AlreadyDone {
		t.Fatal("布局标记已存在时应直接返回 AlreadyDone")
	}
	if len(inputs) != 0 {
		t.Fatalf("布局迁移不应发起嵌入请求，实际收到 %d 条文本", len(inputs))
	}
}
