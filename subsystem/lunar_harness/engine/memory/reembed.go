package memory

// reembed.go 全量重建记忆向量。
//
// 迁移过来的旧记录，其向量是按带 `[群聊: …] [用户: …]: ` 前缀的文本算出来的，
// 而落盘正文已经剥掉前缀，两者对不上。这里以当前落盘正文为准重算向量，
// 保证每条记录的向量与它现在的文本最匹配。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// rebuildEmbeddings 全量重建或只补缺失向量。
//
// onlyMissing=true 时只处理「有正文但没有向量」的记录：标记已匹配、仅个别记录
// 因写入时嵌入失败而缺向量时，不再为一条记录重算整库。
func (d *Store) rebuildEmbeddings(ctx context.Context, onlyMissing bool) (RebuildReport, error) {
	report := RebuildReport{Model: currentEmbeddingModel()}
	if !d.Ready() {
		return report, fmt.Errorf("记忆库未初始化")
	}
	for _, name := range d.partitionNames() {
		snapshot := d.partitionSnapshot(name)
		vectors := make(map[string][]float32, len(snapshot))
		for start := 0; start < len(snapshot); start += embeddingBatchSize {
			end := start + embeddingBatchSize
			if end > len(snapshot) {
				end = len(snapshot)
			}
			texts := make([]string, 0, embeddingBatchSize)
			ids := make([]string, 0, embeddingBatchSize)
			for _, rec := range snapshot[start:end] {
				text := strings.TrimSpace(rec.Content)
				if text == "" || (onlyMissing && len(rec.Embedding) > 0) {
					report.Skipped++
					continue
				}
				report.Total++
				texts = append(texts, text)
				ids = append(ids, rec.ID)
			}
			if len(texts) == 0 {
				continue
			}
			embedded, err := d.embedTexts(ctx, texts)
			if err != nil {
				report.Failed += len(texts)
				logger.Warn("FileManager", "[记忆] 分区 %s 向量重建失败（保留旧向量）: %v", name, err)
				continue
			}
			for index, id := range ids {
				vectors[id] = embedded[index]
			}
		}
		if len(vectors) == 0 {
			continue
		}
		d.mu.Lock()
		updated := 0
		for index := range d.records[name] {
			if vector, ok := vectors[d.records[name][index].ID]; ok {
				d.records[name][index].Embedding = vector
				updated++
			}
		}
		err := d.savePartitionLocked(name)
		d.mu.Unlock()
		if err != nil {
			return report, err
		}
		report.Updated += updated
	}
	if err := d.rebuildTopicsAfterReembed(); err != nil {
		logger.Warn("FileManager", "[记忆] 向量重建后话题质心更新失败: %v", err)
	}
	return report, nil
}

// rebuildTopicsAfterReembed 在向量批量重建后按新向量重算全部话题质心。
func (d *Store) rebuildTopicsAfterReembed() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return fmt.Errorf("记忆库未初始化")
	}
	return d.rebuildTopicsLocked()
}

// EnsureEmbeddingFresh 启动时保证向量与当前模型、当前正文一致。
//
// 标记缺失或模型变化时全量重建；标记匹配时只补「有正文却没有向量」的个别记录，
// 避免一条缺向量触发整库重算。全部成功才写标记；失败时保留标记缺失状态，下次启动继续重试。
func (d *Store) EnsureEmbeddingFresh(ctx context.Context) (RebuildReport, bool, error) {
	model := currentEmbeddingModel()
	marker, marked := readEmbeddingMarker(d.baseDir)
	if marked && marker.Model == model {
		if !d.hasMissingEmbeddings() {
			return RebuildReport{Model: model}, false, nil
		}
		report, err := d.rebuildEmbeddings(ctx, true)
		if err != nil {
			return report, true, err
		}
		if report.Failed > 0 {
			return report, true, fmt.Errorf("%d 条记录向量补全失败", report.Failed)
		}
		if err := writeEmbeddingMarker(d.baseDir, embeddingMarker{
			Model:       model,
			UpdatedAt:   nowUnix(),
			RecordCount: report.Updated,
		}); err != nil {
			return report, true, err
		}
		return report, true, nil
	}
	report, err := d.rebuildEmbeddings(ctx, false)
	if err != nil {
		return report, true, err
	}
	if report.Failed > 0 {
		return report, true, fmt.Errorf("%d 条记录向量重建失败", report.Failed)
	}
	if err := writeEmbeddingMarker(d.baseDir, embeddingMarker{
		Model:       model,
		UpdatedAt:   nowUnix(),
		RecordCount: report.Updated,
	}); err != nil {
		return report, true, err
	}
	return report, true, nil
}

// hasMissingEmbeddings 是否存在「有正文却没有向量」的记录。
func (d *Store) hasMissingEmbeddings() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, records := range d.records {
		for _, rec := range records {
			if strings.TrimSpace(rec.Content) != "" && len(rec.Embedding) == 0 {
				return true
			}
		}
	}
	return false
}

// readEmbeddingMarker 读取向量重建标记；不存在或损坏时返回 false。
func readEmbeddingMarker(baseDir string) (embeddingMarker, bool) {
	var marker embeddingMarker
	if err := readJSONFile(filepath.Join(baseDir, embeddingMarkerFile), &marker); err != nil {
		return embeddingMarker{}, false
	}
	return marker, true
}

// writeEmbeddingMarker 原子写入向量重建标记。
func writeEmbeddingMarker(baseDir string, marker embeddingMarker) error {
	raw, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化向量重建标记失败: %w", err)
	}
	path := filepath.Join(baseDir, embeddingMarkerFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return fmt.Errorf("写入向量重建标记失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换向量重建标记失败: %w", err)
	}
	return nil
}
