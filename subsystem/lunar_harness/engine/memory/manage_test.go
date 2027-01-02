package memory

// manage_test.go 记忆库内容管理的核心路径：
// 集合创建 / 删除、条目新增 / 改写 / 删除；文本条目按正文重算向量，
// 图片条目直接按图片本体生成向量。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// newManagedStore 构造隔离记忆库，并注入进程内先验路由嵌入：
// 文本按正文长度返回向量，图片按图片字节数返回向量。
func newManagedStore(t *testing.T) *Store {
	t.Helper()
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
		vec := []float64{float64(len([]rune(req.Input.Text)))}
		if req.Params.Modality == "image" {
			raw, err := base64.StdEncoding.DecodeString(req.Input.ImageBase64)
			if err != nil {
				return "", err
			}
			vec = []float64{float64(len(raw))}
		}
		raw, _ := json.Marshal(map[string]any{
			"ok":     true,
			"type":   "embed",
			"result": map[string]any{"embedding": vec},
		})
		return string(raw), nil
	})
	t.Cleanup(func() { agentbase.SetNativePriorInvoke(nil) })

	store := newStore(t.TempDir())
	if err := store.EnsureReady(); err != nil {
		t.Fatalf("初始化记忆库失败: %v", err)
	}
	return store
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
	store := newManagedStore(t)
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

	// 重新载入后空集合同样必须存在（依赖二进制分区文件头与 createdAt）。
	reloaded := newStore(store.localDir)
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
	store := newManagedStore(t)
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

	if err := store.UpdateManagedRecord(context.Background(), "读书笔记", id, "第二版正文", ""); err != nil {
		t.Fatalf("改写条目失败: %v", err)
	}
	updated := findRecord(t, store, "读书笔记", id)
	if updated.Content != "第二版正文" || updated.URL != "" {
		t.Fatalf("改写后的正文或图片地址不符: %+v", updated)
	}
	if len(updated.Embedding) == 0 || updated.Embedding[0] != 5 {
		t.Fatalf("改写后向量必须按新正文重算，实际 %+v", updated.Embedding)
	}

	reloaded := newStore(store.localDir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	persisted := findRecord(t, reloaded, "读书笔记", id)
	if persisted.Content != "第二版正文" || len(persisted.Embedding) == 0 || persisted.Embedding[0] != 5 {
		t.Fatalf("改写结果未落盘: %+v", persisted)
	}
}

func TestManagedRecordContentLimit(t *testing.T) {
	store := newManagedStore(t)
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

func TestManagedImageRecordEmbedsImageBody(t *testing.T) {
	oldLocal := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldLocal })

	store := newManagedStore(t)
	if err := store.CreateCollection(EmojiPartition); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	dir := filepath.Join(config.LocalDir, filepath.FromSlash(EmojiFolderRel))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("创建记忆图片目录失败: %v", err)
	}
	first := []byte{0x89, 0x50, 0x4e, 0x47, 1, 2, 3}
	if err := os.WriteFile(filepath.Join(dir, "first.png"), first, 0644); err != nil {
		t.Fatalf("写入第一张图片失败: %v", err)
	}
	second := []byte{0x89, 0x50, 0x4e, 0x47, 4, 5, 6, 7, 8, 9}
	if err := os.WriteFile(filepath.Join(dir, "second.png"), second, 0644); err != nil {
		t.Fatalf("写入第二张图片失败: %v", err)
	}
	firstURL := "/file/read/" + EmojiFolderRel + "/first.png"
	secondURL := "/file/read/" + EmojiFolderRel + "/second.png"

	id, err := store.AddManagedRecord(context.Background(), EmojiPartition, "", firstURL)
	if err != nil {
		t.Fatalf("新增图片条目失败: %v", err)
	}
	added := findRecord(t, store, EmojiPartition, id)
	if added.Content != "" || added.URL != firstURL {
		t.Fatalf("图片条目的内容或地址不符: %+v", added)
	}
	if len(added.Embedding) != 1 || added.Embedding[0] != float32(len(first)) {
		t.Fatalf("图片条目向量应来自图片本体，实得 %v", added.Embedding)
	}

	if err := store.UpdateManagedRecord(context.Background(), EmojiPartition, id, "", secondURL); err != nil {
		t.Fatalf("更新图片条目失败: %v", err)
	}
	updated := findRecord(t, store, EmojiPartition, id)
	if updated.URL != secondURL || len(updated.Embedding) != 1 || updated.Embedding[0] != float32(len(second)) {
		t.Fatalf("更新后向量应重新来自新图片本体，实得 %+v", updated)
	}

	// 本机完整 URL 同样能还原到本地图片。
	fullURL := "http://127.0.0.1:36789" + secondURL
	if err := store.UpdateManagedRecord(context.Background(), EmojiPartition, id, "", fullURL); err != nil {
		t.Fatalf("完整本机 URL 应允许更新: %v", err)
	}

	// 缺失图片或远程图片必须拒绝，且不破坏已有记录。
	if err := store.UpdateManagedRecord(context.Background(), EmojiPartition, id, "", "/file/read/"+EmojiFolderRel+"/missing.png"); err == nil {
		t.Fatal("图片文件缺失时不应允许保存")
	}
	if _, err := store.AddManagedRecord(context.Background(), EmojiPartition, "", "http://example.com/a.png"); err == nil {
		t.Fatal("远程图片地址不应允许入库")
	}
	if _, err := store.AddManagedRecord(context.Background(), EmojiPartition, "", "/file/read/documents/nested.png"); err == nil {
		t.Fatal("表情包目录之外的图片不应允许入库")
	}
	if _, err := store.AddManagedRecord(context.Background(), EmojiPartition, "", "/file/read/"+EmojiFolderRel+"/sub/first.png"); err == nil {
		t.Fatal("表情包目录内不允许子文件夹")
	}
	kept := findRecord(t, store, EmojiPartition, id)
	if kept.URL != fullURL || len(kept.Embedding) != 1 || kept.Embedding[0] != float32(len(second)) {
		t.Fatalf("失败的更新不应改动旧记录，实得 %+v", kept)
	}
}

func TestDeleteManagedRecord(t *testing.T) {
	store := newManagedStore(t)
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
