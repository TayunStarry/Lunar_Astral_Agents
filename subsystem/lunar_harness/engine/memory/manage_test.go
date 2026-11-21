package memory

// manage_test.go 记忆库内容管理的核心路径：
// 集合创建 / 删除、条目新增 / 改写 / 删除，以及改写后向量必须随正文重新生成。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// newManagedStore 构造隔离记忆库，并用本地假嵌入服务保证向量可写。
func newManagedStore(t *testing.T) (*Store, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		type item struct {
			Embedding []float32 `json:"embedding"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{}
		for _, text := range req.Input {
			resp.Data = append(resp.Data, item{Embedding: []float32{float32(len([]rune(text)))}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	oldURL := config.AgentEmbeddingURL
	config.AgentEmbeddingURL = server.URL
	t.Cleanup(func() {
		config.AgentEmbeddingURL = oldURL
		server.Close()
	})

	store := newStore(t.TempDir())
	if err := store.EnsureReady(); err != nil {
		t.Fatalf("初始化记忆库失败: %v", err)
	}
	return store, server
}

// findRecord 在集合内查找记录（测试内部断言使用）。
func findRecord(t *testing.T, store *Store, collection, id string) Record {
	t.Helper()
	store.mu.RLock()
	defer store.mu.RUnlock()
	for _, record := range store.records[collection] {
		if record.ID == id {
			return record
		}
	}
	t.Fatalf("集合 %s 中找不到记录 %s", collection, id)
	return Record{}
}

func TestCreateAndDeleteCollection(t *testing.T) {
	store, _ := newManagedStore(t)
	if err := store.CreateCollection("旅行照片"); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	collections, err := store.ListCollections()
	if err != nil {
		t.Fatalf("读取集合失败: %v", err)
	}
	if len(collections) != 1 || collections[0].Name != "旅行照片" {
		t.Fatalf("集合列表不符: %+v", collections)
	}
	if collections[0].Count != 0 {
		t.Fatalf("新集合应为空，实际 %d 条", collections[0].Count)
	}
	if collections[0].CreatedAt <= 0 {
		t.Fatalf("新集合应写入创建时间")
	}

	// 重新载入后空集合同样必须存在（依赖 records.json 与元数据文件）。
	reloaded := newStore(store.baseDir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	again, err := reloaded.ListCollections()
	if err != nil || len(again) != 1 || again[0].Name != "旅行照片" {
		t.Fatalf("重新载入后集合丢失: %+v, err=%v", again, err)
	}

	if err := store.DeleteCollection("旅行照片"); err != nil {
		t.Fatalf("删除集合失败: %v", err)
	}
	after, err := store.ListCollections()
	if err != nil {
		t.Fatalf("删除后读取失败: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("删除后集合应为空，实际 %+v", after)
	}
}

func TestUpdateManagedRecordReembeds(t *testing.T) {
	store, _ := newManagedStore(t)
	if err := store.CreateCollection("读书笔记"); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	id, err := store.AddManagedRecord(context.Background(), "读书笔记", "第一版", "")
	if err != nil {
		t.Fatalf("新增条目失败: %v", err)
	}
	before := findRecord(t, store, "读书笔记", id)
	if len(before.Embedding) == 0 || before.Embedding[0] != 3 {
		t.Fatalf("新增时应按正文长度生成向量，实际 %+v", before.Embedding)
	}

	if err := store.UpdateManagedRecord(context.Background(), "读书笔记", id, "第二版正文", "http://example.com/a.png"); err != nil {
		t.Fatalf("改写条目失败: %v", err)
	}
	updated := findRecord(t, store, "读书笔记", id)
	if updated.Content != "第二版正文" || updated.URL != "http://example.com/a.png" {
		t.Fatalf("改写后的正文或图片地址不符: %+v", updated)
	}
	if len(updated.Embedding) == 0 || updated.Embedding[0] != 5 {
		t.Fatalf("改写后向量必须按新正文重算，实际 %+v", updated.Embedding)
	}

	reloaded := newStore(store.baseDir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	persisted := findRecord(t, reloaded, "读书笔记", id)
	if persisted.Content != "第二版正文" || len(persisted.Embedding) == 0 || persisted.Embedding[0] != 5 {
		t.Fatalf("改写结果未落盘: %+v", persisted)
	}
}

func TestManagedRecordContentLimit(t *testing.T) {
	store, _ := newManagedStore(t)
	if err := store.CreateCollection("限长"); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	long := strings.Repeat("字", MaxManagedContentRunes+1)
	if _, err := store.AddManagedRecord(context.Background(), "限长", long, ""); err == nil {
		t.Fatalf("超过 %d 字符的正文必须被拒绝", MaxManagedContentRunes)
	}
	records, err := store.CollectionRecords("限长")
	if err != nil {
		t.Fatalf("读取条目失败: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("拒绝后不应写入任何条目，实际 %d 条", len(records))
	}
}

func TestDeleteManagedRecord(t *testing.T) {
	store, _ := newManagedStore(t)
	if err := store.CreateCollection("临时"); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	id, err := store.AddManagedRecord(context.Background(), "临时", "待删除", "")
	if err != nil {
		t.Fatalf("新增条目失败: %v", err)
	}
	if err := store.DeleteManagedRecord("临时", id); err != nil {
		t.Fatalf("删除条目失败: %v", err)
	}
	records, err := store.CollectionRecords("临时")
	if err != nil {
		t.Fatalf("读取条目失败: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("删除后应为空，实际 %d 条", len(records))
	}
}
