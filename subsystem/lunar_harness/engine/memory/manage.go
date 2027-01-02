package memory

// manage.go 记忆库内容管理：集合（分区目录）与集合内条目的增删改查。
//
// 管理面只处理正文、图片地址与时间；向量仍由 Store 的嵌入通道生成并随记录落盘。
// 图片条目用图片本体视觉嵌入，正文只作为可选备注；文本条目用正文文本嵌入。
// 所有写操作都先算向量、再整分区落盘：落盘失败时内存回滚，避免正文与向量不一致。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ListCollections 列出全部记忆集合。
func (d *Store) ListCollections() ([]Collection, error) {
	if !d.Ready() {
		return nil, fmt.Errorf("记忆库未初始化")
	}
	names := d.partitionNames()
	collections := make([]Collection, 0, len(names))
	for _, name := range names {
		records := d.partitionSnapshot(name)
		collections = append(collections, Collection{
			Name:      name,
			Count:     len(records),
			CreatedAt: d.collectionCreatedAt(name, records),
		})
	}
	return collections, nil
}

// collectionCreatedAt 取集合创建时间：优先用二进制头里的 createdAt，旧集合回退为最早一条记录的时间。
func (d *Store) collectionCreatedAt(name string, records []Record) int64 {
	d.mu.RLock()
	created := d.createdAt[name]
	d.mu.RUnlock()
	if created > 0 {
		return created
	}
	var earliest int64
	for _, rec := range records {
		if rec.Timestamp > 0 && (earliest == 0 || rec.Timestamp < earliest) {
			earliest = rec.Timestamp
		}
	}
	return earliest
}

// CreateCollection 新建一个空集合。
func (d *Store) CreateCollection(name string) error {
	name = strings.TrimSpace(name)
	if !validPartitionName(name) {
		return fmt.Errorf("集合名称不合法，不能包含 \\ / : * ? \" < > | 等字符")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	if _, exists := d.records[name]; exists {
		return fmt.Errorf("集合已存在: %s", name)
	}
	if hasPartitionFile(d.localDir, name) {
		return fmt.Errorf("集合已存在: %s", name)
	}
	d.createdAt[name] = nowUnix()
	d.records[name] = []Record{}
	if err := d.savePartitionLocked(name); err != nil {
		delete(d.records, name)
		delete(d.createdAt, name)
		_ = os.Remove(partitionFilePath(d.localDir, name))
		return err
	}
	return nil
}

// DeleteCollection 删除一个集合及其全部条目。
func (d *Store) DeleteCollection(name string) error {
	name = strings.TrimSpace(name)
	if !validPartitionName(name) {
		return fmt.Errorf("集合名称不合法: %s", name)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	if _, exists := d.records[name]; !exists {
		return fmt.Errorf("集合不存在: %s", name)
	}
	if err := os.Remove(partitionFilePath(d.localDir, name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除集合失败: %w", err)
	}
	delete(d.records, name)
	delete(d.createdAt, name)
	d.invalidateImpressionLocked(name)
	return nil
}

// CollectionRecords 返回集合内全部条目（不含向量），按时间倒序。
func (d *Store) CollectionRecords(name string) ([]ManagedRecord, error) {
	name = strings.TrimSpace(name)
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.initialized {
		return nil, fmt.Errorf("记忆库未初始化")
	}
	records, exists := d.records[name]
	if !exists {
		return nil, fmt.Errorf("集合不存在: %s", name)
	}
	out := make([]ManagedRecord, 0, len(records))
	for _, rec := range records {
		out = append(out, ManagedRecord{
			ID:        rec.ID,
			Content:   rec.Content,
			URL:       rec.URL,
			Timestamp: rec.Timestamp,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Timestamp != out[j].Timestamp {
			return out[i].Timestamp > out[j].Timestamp
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// AddManagedRecord 向已有集合写入一条记忆，返回记录 ID。
// 图片条目直接以图片本体生成嵌入向量；文本条目以正文生成嵌入向量。
func (d *Store) AddManagedRecord(ctx context.Context, collection, content, imageURL string) (string, error) {
	text, url, err := validateManagedRecord(content, imageURL)
	if err != nil {
		return "", err
	}
	collection = strings.TrimSpace(collection)
	if !d.collectionExists(collection) {
		return "", fmt.Errorf("集合不存在: %s", collection)
	}
	vector, err := d.embedRecordVector(ctx, text, url)
	if err != nil {
		return "", fmt.Errorf("生成嵌入向量失败: %w", err)
	}
	rec := Record{
		ID:        newRecordID(),
		Content:   text,
		URL:       url,
		Timestamp: nowUnix(),
		Embedding: vector,
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return "", fmt.Errorf("记忆库未初始化")
	}
	before, exists := d.records[collection]
	if !exists {
		return "", fmt.Errorf("集合不存在: %s", collection)
	}
	d.records[collection] = append(before, rec)
	if err := d.savePartitionLocked(collection); err != nil {
		d.records[collection] = before
		return "", err
	}
	d.refreshTopicsLocked(collection)
	d.invalidateImpressionLocked(collection)
	return rec.ID, nil
}

// UpdateManagedRecord 改写一条记忆，并按新内容重新生成嵌入向量。
// 图片条目重新读取图片本体生成向量；文本条目按正文重算。
func (d *Store) UpdateManagedRecord(ctx context.Context, collection, id, content, imageURL string) error {
	text, url, err := validateManagedRecord(content, imageURL)
	if err != nil {
		return err
	}
	collection = strings.TrimSpace(collection)
	if !d.collectionExists(collection) {
		return fmt.Errorf("集合不存在: %s", collection)
	}
	// 先算向量：嵌入失败时正文与旧向量都保持原样，不产生「正文已变、向量没变」的记录。
	vector, err := d.embedRecordVector(ctx, text, url)
	if err != nil {
		return fmt.Errorf("重新生成嵌入向量失败: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	records, exists := d.records[collection]
	if !exists {
		return fmt.Errorf("集合不存在: %s", collection)
	}
	index := -1
	for i := range records {
		if records[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("条目不存在: %s", id)
	}
	original := records[index]
	d.records[collection][index].Content = text
	d.records[collection][index].URL = url
	d.records[collection][index].Embedding = vector
	if err := d.savePartitionLocked(collection); err != nil {
		d.records[collection][index] = original
		return err
	}
	d.resetAndRefreshTopicsLocked(collection)
	d.invalidateImpressionLocked(collection)
	return nil
}

// DeleteManagedRecord 删除集合内的一条记忆。
func (d *Store) DeleteManagedRecord(collection, id string) error {
	collection = strings.TrimSpace(collection)
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	records, exists := d.records[collection]
	if !exists {
		return fmt.Errorf("集合不存在: %s", collection)
	}
	index := -1
	for i := range records {
		if records[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("条目不存在: %s", id)
	}
	next := make([]Record, 0, len(records)-1)
	next = append(next, records[:index]...)
	next = append(next, records[index+1:]...)
	d.records[collection] = next
	if err := d.savePartitionLocked(collection); err != nil {
		d.records[collection] = records
		return err
	}
	d.resetAndRefreshTopicsLocked(collection)
	d.invalidateImpressionLocked(collection)
	return nil
}

// collectionExists 判断集合是否已载入（只读）。
func (d *Store) collectionExists(name string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.initialized {
		return false
	}
	_, exists := d.records[name]
	return exists
}

// validateManagedRecord 校验并归一单条条目：
// 图片条目允许无正文（正文仅作可选备注），文本条目正文必须非空；正文不超过 512 字符。
func validateManagedRecord(content, imageURL string) (string, string, error) {
	text := strings.TrimSpace(content)
	url := strings.TrimSpace(imageURL)
	if count := len([]rune(text)); count > MaxManagedContentRunes {
		return "", "", fmt.Errorf("条目内容超过 %d 字符（当前 %d 字符）", MaxManagedContentRunes, count)
	}
	if url == "" && text == "" {
		return "", "", fmt.Errorf("条目内容不能为空")
	}
	if url != "" {
		if _, _, err := resolveImagePath(url); err != nil {
			return "", "", fmt.Errorf("图片地址无效: %w", err)
		}
	}
	return text, url, nil
}

// readJSONFile 读取 JSON 文件到目标结构。
func readJSONFile(path string, target any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// writeJSONFile 原子写入 JSON 文件（与分区落盘同一套 tmp + rename 语义）。
func writeJSONFile(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
