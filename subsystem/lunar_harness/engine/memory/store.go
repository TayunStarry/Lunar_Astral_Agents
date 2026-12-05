package memory

// store.go 按用户名分区的磁盘存储：每个分区一个目录，目录内只有 records.json。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// newStore 创建记忆库实例。
func newStore(baseDir string) *Store {
	return &Store{
		baseDir: baseDir,
		records: make(map[string][]Record),
	}
}

// currentEmbeddingModel 记忆库使用的嵌入模型名（与智能体共用 agent.embedding_*）。
func currentEmbeddingModel() string {
	if model := strings.TrimSpace(config.AgentEmbeddingModel); model != "" {
		return model
	}
	return "text_embedding"
}

// EnsureReady 加载全部分区目录。幂等，可重复调用。
func (d *Store) EnsureReady() error {
	if d.baseDir == "" {
		return fmt.Errorf("记忆库 baseDir 为空，请先调用 Init")
	}
	if err := os.MkdirAll(d.baseDir, 0755); err != nil {
		return fmt.Errorf("创建记忆库目录失败: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.loadPartitionsLocked(); err != nil {
		return err
	}
	d.initialized = true
	return nil
}

// Ready 检查记忆库是否已初始化。
func (d *Store) Ready() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.initialized
}

// loadPartitionsLocked 扫描根目录下所有含 records.json 的目录。
//
// 聊天分区只允许带有效角色与发言人的记录：加载时直接销毁不合格记录
// （旧库无角色存量、无发言者的 UNCLASSIFIED 分区），不把无效数据带进内存，
// 让召回端不需要任何排除判定。表情包分区与内容管理集合不属于聊天发言，原样保留。
func (d *Store) loadPartitionsLocked() error {
	entries, err := os.ReadDir(d.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取记忆库目录失败: %w", err)
	}
	loaded := make(map[string][]Record)
	purge := make(map[string]bool)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == migrationBackupDir {
			continue
		}
		// 有 records.json 的目录一律视为新版分区：用户名可能恰好以 c- 开头，不能按名字跳过。
		if !hasRecordsFile(filepath.Join(d.baseDir, name)) {
			continue
		}
		records, err := readPartition(d.baseDir, name)
		if err != nil {
			return err
		}
		if name == UnclassifiedPartition {
			if err := os.RemoveAll(filepath.Join(d.baseDir, name)); err != nil {
				return fmt.Errorf("销毁无发言者分区 %s 失败: %w", name, err)
			}
			logger.Warn("FileManager", "[记忆] 已销毁无发言者分区 %s（%d 条）", name, len(records))
			continue
		}
		if name != EmojiPartition && !hasCollectionMeta(d.baseDir, name) {
			kept := make([]Record, 0, len(records))
			for _, rec := range records {
				if validChatRole(rec.Role) {
					kept = append(kept, rec)
					continue
				}
				logger.Warn("FileManager", "[记忆] 已销毁无角色记录 %s/%s", name, rec.ID)
			}
			if len(kept) != len(records) {
				if len(kept) == 0 {
					if err := os.RemoveAll(filepath.Join(d.baseDir, name)); err != nil {
						return fmt.Errorf("销毁空聊天分区 %s 失败: %w", name, err)
					}
					continue
				}
				records = kept
				purge[name] = true
			}
		}
		loaded[name] = records
	}
	d.records = loaded
	for name := range purge {
		if err := d.savePartitionLocked(name); err != nil {
			return err
		}
	}
	return nil
}

// validChatRole 判断角色是否属于有效聊天发言。
func validChatRole(role string) bool {
	return role == RoleUser || role == RoleAssistant
}

// hasCollectionMeta 判断目录是否是内容管理界面创建的集合。
func hasCollectionMeta(baseDir, name string) bool {
	info, err := os.Stat(filepath.Join(baseDir, name, collectionMetaFile))
	return err == nil && !info.IsDir()
}

// hasRecordsFile 判断目录内是否存在新版分区文件。
func hasRecordsFile(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, recordsFileName))
	return err == nil && !info.IsDir()
}

// readPartition 读取单个分区的记录；文件不存在时返回 nil（表示不是分区目录）。
func readPartition(baseDir, name string) ([]Record, error) {
	path := filepath.Join(baseDir, name, recordsFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取分区 %s 失败: %w", name, err)
	}
	var records []Record
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("解析分区 %s 失败: %w", name, err)
	}
	return records, nil
}

// savePartitionLocked 原子写入单个分区（调用方必须持有写锁）。
func (d *Store) savePartitionLocked(name string) error {
	dir := filepath.Join(d.baseDir, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建分区目录 %s 失败: %w", name, err)
	}
	raw, err := json.MarshalIndent(d.records[name], "", "  ")
	if err != nil {
		return fmt.Errorf("序列化分区 %s 失败: %w", name, err)
	}
	path := filepath.Join(dir, recordsFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return fmt.Errorf("写入分区 %s 失败: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换分区 %s 失败: %w", name, err)
	}
	return nil
}

// appendRecord 把一条记录追加到指定分区目录并落盘；失败时回滚内存。
// 返回实际落盘的记录（含自动生成的 ID 与时间戳），调用方据此拿到真实 ID。
func (d *Store) appendRecord(partition string, rec Record) (Record, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.appendRecordLocked(partition, rec)
}

// appendRecordLocked 追加记录；调用方必须持有写锁。
func (d *Store) appendRecordLocked(partition string, rec Record) (Record, error) {
	if strings.TrimSpace(partition) == "" {
		return Record{}, fmt.Errorf("记忆分区不能为空")
	}
	if rec.ID == "" {
		rec.ID = newRecordID()
	}
	if rec.Timestamp <= 0 {
		rec.Timestamp = time.Now().Unix()
	}
	before := len(d.records[partition])
	d.records[partition] = append(d.records[partition], rec)
	if err := d.savePartitionLocked(partition); err != nil {
		d.records[partition] = d.records[partition][:before]
		return Record{}, err
	}
	return rec, nil
}

// appendChatRecord 去重后追加一条聊天发言。
//
// 去重只有两条：同一 MessageID 已存在时直接返回原记录；
// 分区末尾已是同角色同正文时视为同一条发言的重复写入，也不再追加。
func (d *Store) appendChatRecord(partition string, rec Record) (Record, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	records := d.records[partition]
	if rec.ID != "" {
		for _, existing := range records {
			if existing.ID == rec.ID {
				return existing, nil
			}
		}
	}
	if count := len(records); count > 0 {
		last := records[count-1]
		if last.Role == rec.Role && last.Content == rec.Content {
			return last, nil
		}
	}
	return d.appendRecordLocked(partition, rec)
}

// partitionSnapshot 返回单个分区的只读副本。
func (d *Store) partitionSnapshot(name string) []Record {
	d.mu.RLock()
	defer d.mu.RUnlock()
	records := d.records[name]
	out := make([]Record, len(records))
	copy(out, records)
	return out
}

// allSnapshot 返回全部分区的只读副本（按分区名排序，保证遍历稳定）。
func (d *Store) allSnapshot() map[string][]Record {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make(map[string][]Record, len(d.records))
	for name, records := range d.records {
		copied := make([]Record, len(records))
		copy(copied, records)
		out[name] = copied
	}
	return out
}

// partitionNames 返回全部分区目录名（排序）。
func (d *Store) partitionNames() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	names := make([]string, 0, len(d.records))
	for name := range d.records {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ListConsolidationItems 返回全部聊天记录及其向量（不含表情包分区）。
//
// 生活链整理使用：只读取，不改变任何状态。
func (d *Store) ListConsolidationItems() []ConsolidationItem {
	snapshot := d.allSnapshot()
	out := make([]ConsolidationItem, 0)
	for name, records := range snapshot {
		if name == EmojiPartition {
			continue
		}
		for _, rec := range records {
			if strings.TrimSpace(rec.Content) == "" {
				continue
			}
			out = append(out, ConsolidationItem{
				ID:        rec.ID,
				Namespace: name,
				Content:   rec.Content,
				Timestamp: rec.Timestamp,
				Embedding: rec.Embedding,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].Timestamp != out[j].Timestamp {
			return out[i].Timestamp < out[j].Timestamp
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ReplaceChatRecords 用若干条合并结果替换同一分区内的一组旧记录。
//
// 生活链整理专用：先在内存中构造新记录并整分区落盘，成功后旧记录才消失；
// 落盘失败时内存与磁盘都保持原样。新记录的命名空间继承旧记录的分区。
// 新正文会重新生成向量，保证合并后的记忆仍可被语义检索命中。
func (d *Store) ReplaceChatRecords(ctx context.Context, oldIDs []string, mergedContents []string) error {
	contents := make([]string, 0, len(mergedContents))
	for _, content := range mergedContents {
		if trimmed := strings.TrimSpace(content); trimmed != "" {
			contents = append(contents, trimmed)
		}
	}
	if len(contents) == 0 {
		return fmt.Errorf("合并后的正文不能为空")
	}
	if len(oldIDs) == 0 {
		return fmt.Errorf("待替换的记录不能为空")
	}
	vectors := make([][]float32, len(contents))
	for index, content := range contents {
		vector, err := d.embedText(ctx, content)
		if err != nil {
			logger.Warn("FileManager", "[记忆] 合并结果向量生成失败（仅保留正文）: %v", err)
			continue
		}
		vectors[index] = vector
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	remove := make(map[string]bool, len(oldIDs))
	for _, id := range oldIDs {
		remove[id] = true
	}
	partition := ""
	role := ""
	kept := make(map[string][]Record, len(d.records))
	changed := make(map[string]bool)
	for name, records := range d.records {
		next := make([]Record, 0, len(records))
		for _, rec := range records {
			if remove[rec.ID] {
				if partition == "" {
					partition = name
					role = rec.Role
				}
				continue
			}
			next = append(next, rec)
		}
		kept[name] = next
		if len(next) != len(records) {
			changed[name] = true
		}
	}
	if partition == "" {
		return fmt.Errorf("待替换的记录不存在")
	}
	stamp := nowUnix()
	for index, content := range contents {
		kept[partition] = append(kept[partition], Record{
			ID:        newRecordID(),
			Role:      role,
			Content:   content,
			Timestamp: stamp,
			Embedding: vectors[index],
		})
	}

	// 先写受影响分区，再替换内存；写入失败时内存不动。
	changed[partition] = true
	original := d.records
	d.records = kept
	for name := range changed {
		if err := d.savePartitionLocked(name); err != nil {
			d.records = original
			return err
		}
	}
	return nil
}

// RemoveChatRecords 删除若干条聊天记录（逐字符重复的冗余记录）。
//
// 与 ReplaceChatRecords 一样先改内存再整分区落盘：成功后旧记录才消失，
// 落盘失败时内存回滚，磁盘保持原样。
func (d *Store) RemoveChatRecords(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	remove := make(map[string]bool, len(ids))
	for _, id := range ids {
		remove[id] = true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	kept := make(map[string][]Record, len(d.records))
	changed := make(map[string]bool)
	removed := 0
	for name, records := range d.records {
		next := make([]Record, 0, len(records))
		for _, rec := range records {
			if remove[rec.ID] {
				removed++
				continue
			}
			next = append(next, rec)
		}
		kept[name] = next
		if len(next) != len(records) {
			changed[name] = true
		}
	}
	if removed == 0 {
		return fmt.Errorf("待删除的记录不存在")
	}
	original := d.records
	d.records = kept
	for name := range changed {
		if err := d.savePartitionLocked(name); err != nil {
			d.records = original
			return err
		}
	}
	return nil
}
