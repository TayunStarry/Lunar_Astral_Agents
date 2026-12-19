package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBinaryPartitionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	created := int64(1700000000)
	records := []Record{
		{ID: "r1", Role: RoleUser, Content: "今晚吃什么？火锅还是烧烤", URL: "https://example.com/a", Timestamp: 101, Embedding: []float32{0.1, -0.2, 0.3}},
		{ID: "r2", Role: RoleAssistant, Content: "去游戏里吃旅行套餐吧", Timestamp: 102, Embedding: []float32{1, 2}},
	}
	path := partitionFilePath(dir, "月华")
	if err := writePartitionFile(path, created, records); err != nil {
		t.Fatalf("写入二进制分区失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "月华")); !os.IsNotExist(err) {
		t.Fatalf("不应创建用户名子目录: %v", err)
	}
	gotCreated, got, err := readPartitionFile(path)
	if err != nil {
		t.Fatalf("读取二进制分区失败: %v", err)
	}
	if gotCreated != created || len(got) != len(records) {
		t.Fatalf("头部或条数不符: created=%d len=%d", gotCreated, len(got))
	}
	for i := range records {
		if got[i].ID != records[i].ID || got[i].Role != records[i].Role || got[i].Content != records[i].Content ||
			got[i].URL != records[i].URL || got[i].Timestamp != records[i].Timestamp || len(got[i].Embedding) != len(records[i].Embedding) {
			t.Fatalf("记录 %d 不一致: got=%+v want=%+v", i, got[i], records[i])
		}
		for j := range records[i].Embedding {
			if got[i].Embedding[j] != records[i].Embedding[j] {
				t.Fatalf("记录 %d 向量不一致", i)
			}
		}
	}
	// 破坏正文 CRC 必须报错，而不是静默读出脏数据。
	raw, _ := os.ReadFile(path)
	raw[len(raw)-1] ^= 0xff
	if _, _, err := decodePartition(raw); err == nil {
		t.Fatal("损坏的二进制分区应报校验错误")
	}
}

func TestMigrateDirectoryPartitionsToFlatBinary(t *testing.T) {
	dir := t.TempDir()
	// 构造 v4 目录式布局：聊天分区 alice 与带 collection.json 的空集合「读书」。
	aliceDir := filepath.Join(dir, "alice")
	if err := os.MkdirAll(aliceDir, 0755); err != nil {
		t.Fatal(err)
	}
	legacy := []Record{
		{ID: "a1", Role: RoleUser, Content: "旧目录里的有效发言", Timestamp: 1},
		{ID: "a2", Content: "无角色记录应被清理", Timestamp: 2},
	}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(aliceDir, recordsFileName), raw, 0644); err != nil {
		t.Fatal(err)
	}
	bookDir := filepath.Join(dir, "读书")
	if err := os.MkdirAll(bookDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(bookDir, collectionMetaFile), collectionMeta{CreatedAt: 12345}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookDir, recordsFileName), []byte("[]"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeLayoutMarker(dir, layoutMarker{Version: 4}); err != nil {
		t.Fatal(err)
	}

	d := newStore(dir)
	if _, err := d.MigrateLegacy(); err != nil {
		t.Fatalf("布局迁移失败: %v", err)
	}
	if _, err := os.Stat(partitionFilePath(dir, "alice")); err != nil {
		t.Fatalf("应生成 alice.bin: %v", err)
	}
	if _, err := os.Stat(partitionFilePath(dir, "读书")); err != nil {
		t.Fatalf("应生成 读书.bin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alice")); !os.IsNotExist(err) {
		t.Fatalf("迁移完成后旧用户目录应被移除: %v", err)
	}
	reloaded := newStore(dir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	alice := reloaded.partitionSnapshot("alice")
	if len(alice) != 1 || alice[0].ID != "a1" {
		t.Fatalf("迁移后应只保留有效记录，实得 %+v", alice)
	}
	cols, err := reloaded.ListCollections()
	if err != nil {
		t.Fatalf("列出集合失败: %v", err)
	}
	found := false
	for _, c := range cols {
		if c.Name == "读书" && c.CreatedAt == 12345 {
			found = true
		}
	}
	if !found {
		t.Fatalf("迁移后空集合及创建时间应保留: %+v", cols)
	}
	marker, ok := readLayoutMarker(dir)
	if !ok || marker.Version != layoutVersion {
		t.Fatalf("迁移标记应升级到 v%d: %+v", layoutVersion, marker)
	}
}

func TestTopicCentroidWindowAndMerge(t *testing.T) {
	dir := t.TempDir()
	d := newStore(dir)
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	makeRecords := func(prefix string, vec []float32, text string, count int) []Record {
		out := make([]Record, count)
		for i := range out {
			out[i] = Record{
				ID:        prefix + "-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26%10)),
				Role:      RoleUser,
				Content:   text,
				Timestamp: int64(i + 1),
				Embedding: append([]float32(nil), vec...),
			}
		}
		return out
	}
	// 200 条 [1,0] 命中第一个窗口，生成话题 1。
	d.mu.Lock()
	d.records["alice"] = append(d.records["alice"], makeRecords("g", []float32{1, 0}, "今晚一起打游戏开黑", TopicWindowSize)...)
	d.refreshTopicsLocked("alice")
	d.mu.Unlock()
	profile, ok := d.GetTopicProfile("alice")
	if !ok || len(profile.Topics) != 1 || profile.Topics[0].Samples != TopicWindowSize {
		t.Fatalf("首个窗口应生成 1 个话题: %+v", profile)
	}
	if len(profile.Topics[0].Keywords) == 0 {
		t.Fatal("话题应带有关键词")
	}
	// 再追加 200 条同样向量：桶 2 应与话题 1 合并，样本数累计 400。
	d.mu.Lock()
	d.records["alice"] = append(d.records["alice"], makeRecords("m", []float32{1, 0}, "今晚一起打游戏开黑", TopicWindowSize)...)
	d.refreshTopicsLocked("alice")
	d.mu.Unlock()
	profile, _ = d.GetTopicProfile("alice")
	if len(profile.Topics) != 1 || profile.Topics[0].Samples != 2*TopicWindowSize {
		t.Fatalf("相似质心应加权合并: %+v", profile.Topics)
	}
	// 追加 200 条正交向量：生成第二个话题。
	d.mu.Lock()
	d.records["alice"] = append(d.records["alice"], makeRecords("t", []float32{0, 1}, "周末去旅游吃火锅", TopicWindowSize)...)
	d.refreshTopicsLocked("alice")
	d.mu.Unlock()
	profile, _ = d.GetTopicProfile("alice")
	if len(profile.Topics) != 2 {
		t.Fatalf("正交质心应生成第二个话题: %+v", profile.Topics)
	}
	// 持久化后重新加载仍可见。
	reloaded := newStore(dir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	again, ok := reloaded.GetTopicProfile("alice")
	if !ok || len(again.Topics) != 2 || again.ComputedBucket != 3 {
		t.Fatalf("话题状态未持久化: %+v", again)
	}
}
