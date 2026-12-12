package memory

// store.go 按用户名分区的磁盘存储：每个分区一个目录，目录内只有 records.json。

import (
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
func (d *Store) appendChatRecord(partition string, rec Record) (Record, error) {
	saved, err := d.appendChatRecords(partition, []Record{rec})
	if err != nil {
		return Record{}, err
	}
	if len(saved) == 0 {
		return Record{}, nil
	}
	return saved[0], nil
}

// appendChatRecords 去重后追加一批聊天发言，同一分区只落盘一次。
//
// 去重规则与单条写入一致：同一 MessageID 已存在时直接复用原记录；
// 分区末尾已是同角色同正文时视为同一条发言的重复写入，也不再追加。
func (d *Store) appendChatRecords(partition string, recs []Record) ([]Record, error) {
	if strings.TrimSpace(partition) == "" {
		return nil, fmt.Errorf("记忆分区不能为空")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	before := len(d.records[partition])
	existing := make(map[string]Record, before)
	for _, record := range d.records[partition] {
		if record.ID != "" {
			existing[record.ID] = record
		}
	}
	saved := make([]Record, 0, len(recs))
	for _, rec := range recs {
		if rec.ID != "" {
			if found, ok := existing[rec.ID]; ok {
				saved = append(saved, found)
				continue
			}
		}
		if count := len(d.records[partition]); count > 0 {
			last := d.records[partition][count-1]
			if last.Role == rec.Role && last.Content == rec.Content {
				saved = append(saved, last)
				continue
			}
		}
		if rec.ID == "" {
			rec.ID = newRecordID()
		}
		if rec.Timestamp <= 0 {
			rec.Timestamp = time.Now().Unix()
		}
		d.records[partition] = append(d.records[partition], rec)
		existing[rec.ID] = rec
		saved = append(saved, rec)
	}
	if len(d.records[partition]) == before {
		return saved, nil
	}
	if err := d.savePartitionLocked(partition); err != nil {
		d.records[partition] = d.records[partition][:before]
		return nil, err
	}
	return saved, nil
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
