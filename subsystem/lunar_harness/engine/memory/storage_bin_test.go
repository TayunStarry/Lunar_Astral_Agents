package memory

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/database"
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
	if _, err := os.Stat(filepath.Join(dir, "database", "bin", "月华.bin")); err != nil {
		t.Fatalf("分区文件应位于 database/bin: %v", err)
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

func TestStoreUsesSuffixFolders(t *testing.T) {
	localDir := t.TempDir()
	d := newStore(localDir)
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	if _, err := d.appendRecord("alice", Record{ID: "a1", Role: RoleUser, Content: "你好", Timestamp: 1}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := writeEmbeddingMarker(localDir, embeddingMarker{Model: "m", UpdatedAt: 1}); err != nil {
		t.Fatalf("写入向量标记失败: %v", err)
	}
	d.mu.Lock()
	if err := d.saveTopicsLocked(); err != nil {
		d.mu.Unlock()
		t.Fatalf("写入话题失败: %v", err)
	}
	if err := d.saveImpressionsLocked(); err != nil {
		d.mu.Unlock()
		t.Fatalf("写入印象失败: %v", err)
	}
	d.mu.Unlock()
	if _, err := os.Stat(filepath.Join(localDir, "database", "bin", "alice.bin")); err != nil {
		t.Fatalf("分区应落在 database/bin: %v", err)
	}
	for _, name := range []string{topicsFileName, impressionsFileName, embeddingMarkerFile} {
		if _, err := os.Stat(database.PathFor(localDir, name)); err != nil {
			t.Fatalf("元数据 %s 应按后缀落在 database/json: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(localDir, "database", "memory", name)); !os.IsNotExist(err) {
			t.Fatalf("不应再创建 database/memory 旧目录: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(localDir, "database", "memory")); !os.IsNotExist(err) {
		t.Fatalf("不应再创建 database/memory 旧目录: %v", err)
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
