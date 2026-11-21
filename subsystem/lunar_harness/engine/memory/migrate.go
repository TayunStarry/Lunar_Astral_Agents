package memory

// migrate.go 旧库启动迁移：把 store-all / c-* 分片一次性迁移到按用户名分区的目录结构。
//
// 迁移只认旧正文里保存的前缀（v7 迁移把原始前缀写进了 legacy_prefix）：
//   - 记录带图片地址（url 字段或正文里的图片链接，本地绝对路径与 http 均可，
//     路径以图片扩展名结尾）→ EMOTIONAL_EXPRESSION；
//   - 其余有用户名 → 该用户名原文目录；
//   - 群名与无法归属的正文 → 群名丢弃，归 UNCLASSIFIED_BACKBONE。
//
// 旧命名空间与目录名里的「表情包」字样都不参与判断；图片记录没有正文时保留 url 字段。
// 迁移完成后核对新库条数：与旧库一致才清理旧版文件，最后写 memory_layout.json；
// 标记存在时直接返回，不重复迁移。布局升级结束后接着做一次向量全量重建
// （旧向量可能是按带前缀文本算的），完成标记见 memory_embedding.json。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// MigrateLegacy 数据库升级主流程：先升级磁盘布局，再全量重建向量。
//
// 向量重建是升级的固定一步：迁移过来的记录，其向量是按带群名/用户名前缀的旧文本
// 算出来的，与现已剥离前缀的正文对不上。重建失败只告警，不影响布局升级结果，
// 下次启动凭缺失的标记重试。
func (d *Store) MigrateLegacy() (MigrateReport, error) {
	report, err := d.migrateLayout()
	if err != nil {
		return report, err
	}
	if err := d.rebuildEmbeddingsOnUpgrade(&report); err != nil {
		logger.Warn("LunarHarness", "[记忆] 向量全量重建未完成（下次启动重试）: %v", err)
	}
	return report, nil
}

// rebuildEmbeddingsOnUpgrade 升级流程内的向量重建，结果写回升级报告。
func (d *Store) rebuildEmbeddingsOnUpgrade(report *MigrateReport) error {
	rebuild, rebuilt, err := d.EnsureEmbeddingFresh(context.Background())
	if !rebuilt {
		return err
	}
	report.EmbeddingRebuilt = true
	report.EmbeddingUpdated = rebuild.Updated
	if err != nil {
		return err
	}
	logger.Info("LunarHarness", "[记忆] 向量全量重建完成：模型 %s，重算 %d 条，跳过 %d 条（无正文）",
		rebuild.Model, rebuild.Updated, rebuild.Skipped)
	return nil
}

// migrateLayout 执行一次性磁盘布局升级（旧分片 → 按用户名分区）。
func (d *Store) migrateLayout() (MigrateReport, error) {
	var report MigrateReport
	if d.baseDir == "" {
		return report, fmt.Errorf("记忆库 baseDir 为空，请先调用 Init")
	}
	if err := d.EnsureReady(); err != nil {
		return report, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if marker, ok := readLayoutMarker(d.baseDir); ok && marker.Version >= layoutVersion {
		report.AlreadyDone = true
		report.Version = marker.Version
		report.Partitions = marker.Partitions
		report.RecordCount = marker.RecordCount
		return report, nil
	}

	legacyDirs, err := legacyShardDirs(d.baseDir)
	if err != nil {
		return report, err
	}
	docs, embeddings := readLegacyDocs(legacyDirs)
	seen := make(map[string]bool)
	for _, records := range d.records {
		for _, rec := range records {
			seen[rec.ID] = true
		}
	}
	for _, doc := range docs {
		if doc.ID == "" || seen[doc.ID] {
			continue
		}
		partition, rec, ok := legacyRecord(doc, embeddings[doc.ID])
		if !ok {
			continue
		}
		seen[doc.ID] = true
		d.records[partition] = append(d.records[partition], rec)
		report.RecordCount++
	}

	// 已迁移过的机器一次性纠正：正文带图片 URL 却不在表情包分区的记录移过去。
	moved, err := d.correctEmojiPartitionsLocked()
	if err != nil {
		return report, err
	}
	if moved > 0 {
		logger.Info("LunarHarness", "[记忆] 表情包分区纠正：移动 %d 条正文含图片链接的记录", moved)
	}

	names := make([]string, 0, len(d.records))
	for name := range d.records {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if len(d.records[name]) == 0 {
			continue
		}
		if err := d.savePartitionLocked(name); err != nil {
			return report, err
		}
	}
	report.Partitions = names
	report.Version = layoutVersion
	report.RecordCount = d.totalRecordsLocked()

	// 清理旧版文件前必须先确认新库条数与旧库一致：
	// 条数不一致说明有文档未落盘，此时保留旧文件并报错，避免不可逆的数据丢失。
	if len(docs) > 0 {
		legacyCount := countLegacyIDs(docs)
		if report.RecordCount != legacyCount {
			return report, fmt.Errorf(
				"新库记录数 %d 与旧库 %d 不一致，已中止清理并保留旧版文件",
				report.RecordCount, legacyCount)
		}
		deleted, err := cleanupLegacyFiles(d.baseDir, legacyDirs)
		if err != nil {
			return report, err
		}
		logger.Info("LunarHarness", "[记忆] 旧版记忆文件清理完成：删除 %d 个", len(deleted))
	}

	if err := writeLayoutMarker(d.baseDir, layoutMarker{
		Version:     layoutVersion,
		MigratedAt:  nowUnix(),
		Partitions:  names,
		RecordCount: report.RecordCount,
	}); err != nil {
		return report, err
	}
	return report, nil
}

// totalRecordsLocked 统计内存中的记录总数（调用方需持有锁）。
func (d *Store) totalRecordsLocked() int {
	total := 0
	for _, records := range d.records {
		total += len(records)
	}
	return total
}

// countLegacyIDs 统计旧版文档中唯一且非空的 ID 数。
func countLegacyIDs(docs []legacyDocument) int {
	seen := make(map[string]bool, len(docs))
	for _, doc := range docs {
		if doc.ID != "" {
			seen[doc.ID] = true
		}
	}
	return len(seen)
}

// cleanupLegacyFiles 删除旧版记忆存储文件与残留元数据。
//
// 只在新库写入完成且条数校验通过后调用；标记文件 memory_layout.json 保留。
// 根目录的 records.json 是旧实现把 "." 用户名写到记忆库根目录留下的残留，
// 其记录已迁移进 UNCLASSIFIED_BACKBONE，故一并删除。
func cleanupLegacyFiles(baseDir string, legacyDirs []string) ([]string, error) {
	deleted := make([]string, 0)
	remove := func(path string) error {
		err := os.Remove(path)
		if err == nil {
			deleted = append(deleted, path)
			return nil
		}
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("删除旧版文件 %s 失败: %w", path, err)
	}
	for _, dir := range legacyDirs {
		for _, pattern := range []string{legacyDocumentsPattern, legacyEmbeddingsPattern} {
			matches, _ := filepath.Glob(filepath.Join(dir, pattern))
			sort.Strings(matches)
			for _, path := range matches {
				if err := remove(path); err != nil {
					return deleted, err
				}
			}
		}
		for _, name := range []string{legacyClustersFile, legacyShardMetaFile, legacyMemoryMetaFile} {
			if err := remove(filepath.Join(dir, name)); err != nil {
				return deleted, err
			}
		}
		// 仅当目录已空时删除；未知文件保留原样。
		_ = os.Remove(dir)
	}
	for _, name := range []string{
		legacyMemoryMetaFile,
		legacyClustersFile,
		legacyKeywordIndexFile,
		recordsFileName,
	} {
		if err := remove(filepath.Join(baseDir, name)); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// legacyRecord 把一条旧文档转换成新记录，并给出它应落入的分区目录名。
//
// 分区判定只有一条特殊规则：正文里出现图片 URL 即归 EMOTIONAL_EXPRESSION；
// 其余按旧前缀里的用户名归属，用户名不合法或缺失归 UNCLASSIFIED_BACKBONE。
func legacyRecord(doc legacyDocument, embedding []float32) (string, Record, bool) {
	kind := strings.ToLower(strings.TrimSpace(doc.Type))
	url := strings.TrimSpace(doc.URL)
	content := strings.TrimSpace(doc.Content)
	partition := UnclassifiedPartition
	if kind != "image" && kind != "audio" {
		raw := doc.Content
		if prefix := strings.TrimSpace(doc.LegacyPrefix); prefix != "" {
			raw = prefix + doc.Content
		}
		parts := SplitConversationPrefix(raw)
		content = strings.TrimSpace(parts.Body)
		if content == "" {
			content = strings.TrimSpace(doc.Content)
		}
		partition = strings.TrimSpace(parts.UserName)
		if !validPartitionName(partition) {
			partition = UnclassifiedPartition
		}
	}
	if content == "" && url == "" {
		return "", Record{}, false
	}
	rec := Record{
		ID:        doc.ID,
		Content:   content,
		Timestamp: doc.Timestamp,
		Embedding: embedding,
	}
	if kind == "image" || kind == "audio" {
		rec.URL = url
	}
	// 表情包只看记录上的图片地址（url 字段或正文里的图片链接）。
	if recordHasImageAddress(rec) {
		partition = EmojiPartition
	}
	return partition, rec, true
}

// legacyShardDirs 列出旧版分片目录（store-all、c-* 以及含 documents_*.json 的目录）。
func legacyShardDirs(baseDir string) ([]string, error) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取记忆库目录失败: %w", err)
	}
	dirs := make([]string, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == migrationBackupDir {
			continue
		}
		dir := filepath.Join(baseDir, name)
		if name == legacyStoreDir || strings.HasPrefix(name, legacyClusterPrefix) || hasLegacyShards(dir) {
			dirs = append(dirs, dir)
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

// hasLegacyShards 目录内是否存在旧版文档分片。
func hasLegacyShards(dir string) bool {
	matches, _ := filepath.Glob(filepath.Join(dir, legacyDocumentsPattern))
	return len(matches) > 0
}

// readLegacyDocs 读取全部分片文档与向量。
func readLegacyDocs(dirs []string) ([]legacyDocument, map[string][]float32) {
	docs := make([]legacyDocument, 0)
	embeddings := make(map[string][]float32)
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, legacyDocumentsPattern))
		sort.Strings(files)
		for _, file := range files {
			var chunk []legacyDocument
			if err := readJSONFile(file, &chunk); err != nil {
				continue
			}
			docs = append(docs, chunk...)
		}
		vectorFiles, _ := filepath.Glob(filepath.Join(dir, legacyEmbeddingsPattern))
		sort.Strings(vectorFiles)
		for _, file := range vectorFiles {
			var chunk []legacyEmbedding
			if err := readJSONFile(file, &chunk); err != nil {
				continue
			}
			for _, item := range chunk {
				if item.ID != "" && len(item.Embedding) > 0 {
					embeddings[item.ID] = item.Embedding
				}
			}
		}
	}
	return docs, embeddings
}

// readJSONFile 读取 JSON 文件到目标结构。
func readJSONFile(path string, target any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// readLayoutMarker 读取迁移标记；不存在或损坏时返回 false。
func readLayoutMarker(baseDir string) (layoutMarker, bool) {
	var marker layoutMarker
	if err := readJSONFile(filepath.Join(baseDir, layoutMarkerFile), &marker); err != nil {
		return layoutMarker{}, false
	}
	return marker, true
}

// writeLayoutMarker 原子写入迁移标记。
func writeLayoutMarker(baseDir string, marker layoutMarker) error {
	raw, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化迁移标记失败: %w", err)
	}
	path := filepath.Join(baseDir, layoutMarkerFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return fmt.Errorf("写入迁移标记失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换迁移标记失败: %w", err)
	}
	return nil
}
