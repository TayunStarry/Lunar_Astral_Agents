package memory

// reembed.go 全量重建记忆向量。
//
// 文本条目按落盘正文重算向量；图片条目直接读取图片本体生成视觉嵌入向量。
// 启动时根据模型与图片向量化版本决定全量重建、图片分区重建或只补缺失向量。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// rebuildEmbeddings 重建记忆向量。
//
// onlyMissing=true 时只处理缺向量的记录；imagesOnly=true 时只重算图片条目。
// 单条图片记录嵌入失败时保留旧向量并计入 Failed，不阻断其它记录。
func (d *Store) rebuildEmbeddings(ctx context.Context, onlyMissing, imagesOnly bool) (RebuildReport, error) {
	report := RebuildReport{Model: currentEmbeddingModel()}
	if !d.Ready() {
		return report, fmt.Errorf("记忆库未初始化")
	}
	for _, name := range d.partitionNames() {
		snapshot := d.partitionSnapshot(name)
		vectors := make(map[string][]float32, len(snapshot))

		if !imagesOnly {
			texts := make([]string, 0, embeddingBatchSize)
			ids := make([]string, 0, embeddingBatchSize)
			flush := func() {
				if len(texts) == 0 {
					return
				}
				batchTexts, batchIDs := texts, ids
				texts, ids = make([]string, 0, embeddingBatchSize), make([]string, 0, embeddingBatchSize)
				embedded, err := d.embedTexts(ctx, batchTexts)
				if err != nil {
					report.Failed += len(batchTexts)
					logger.Warn("FileManager", "[记忆] 分区 %s 向量重建失败（保留旧向量）: %v", name, err)
					return
				}
				for index, id := range batchIDs {
					vectors[id] = embedded[index]
				}
			}
			for _, rec := range snapshot {
				if isImageRecord(rec) {
					continue
				}
				text := strings.TrimSpace(rec.Content)
				if text == "" {
					report.Skipped++
					continue
				}
				if onlyMissing && len(rec.Embedding) > 0 {
					report.Skipped++
					continue
				}
				report.Total++
				texts = append(texts, text)
				ids = append(ids, rec.ID)
				if len(texts) >= embeddingBatchSize {
					flush()
				}
			}
			flush()
		}

		for _, rec := range snapshot {
			if !isImageRecord(rec) {
				continue
			}
			if onlyMissing && len(rec.Embedding) > 0 {
				report.Skipped++
				continue
			}
			report.Total++
			vector, err := embedImageURL(ctx, rec.URL)
			if err != nil {
				report.Failed++
				logger.Warn("FileManager", "[记忆] 分区 %s 图片记录 %s 向量生成失败（保留旧向量）: %v", name, rec.ID, err)
				continue
			}
			vectors[rec.ID] = vector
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

// EnsureEmbeddingFresh 启动时保证向量与当前模型、当前内容形态一致。
//
//   - 标记缺失或模型变化：全量重建文本与图片向量；
//   - 图片向量化版本变化：只重算图片条目向量（一次性切换为图片本体嵌入）；
//   - 其余情况：只补「有正文/有图片却没有向量」的个别记录，不重算整库。
//
// 全部成功才写标记；失败时保留旧标记，下次启动继续重试。
func (d *Store) EnsureEmbeddingFresh(ctx context.Context) (RebuildReport, bool, error) {
	model := currentEmbeddingModel()
	marker, marked := readEmbeddingMarker(d.baseDir)
	if !marked || marker.Model != model {
		report, err := d.rebuildEmbeddings(ctx, false, false)
		if err != nil {
			return report, true, err
		}
		if report.Failed > 0 {
			return report, true, fmt.Errorf("%d 条记录向量重建失败", report.Failed)
		}
		if err := writeEmbeddingMarker(d.baseDir, embeddingMarker{
			Model:        model,
			ImageVersion: imageEmbeddingVersion,
			UpdatedAt:    nowUnix(),
			RecordCount:  report.Updated,
		}); err != nil {
			return report, true, err
		}
		return report, true, nil
	}

	report := RebuildReport{Model: model}
	changed := false
	if marker.ImageVersion != imageEmbeddingVersion {
		imageReport, err := d.rebuildEmbeddings(ctx, false, true)
		mergeRebuildReport(&report, imageReport)
		if err != nil {
			return report, true, err
		}
		if imageReport.Failed > 0 {
			return report, true, fmt.Errorf("%d 条图片记录向量重建失败", imageReport.Failed)
		}
		if err := writeEmbeddingMarker(d.baseDir, embeddingMarker{
			Model:        model,
			ImageVersion: imageEmbeddingVersion,
			UpdatedAt:    nowUnix(),
			RecordCount:  imageReport.Updated,
		}); err != nil {
			return report, true, err
		}
		changed = true
	}
	if d.hasMissingEmbeddings() {
		repairReport, err := d.rebuildEmbeddings(ctx, true, false)
		mergeRebuildReport(&report, repairReport)
		if err != nil {
			return report, true, err
		}
		if repairReport.Failed > 0 {
			return report, true, fmt.Errorf("%d 条记录向量补全失败", repairReport.Failed)
		}
		if err := writeEmbeddingMarker(d.baseDir, embeddingMarker{
			Model:        model,
			ImageVersion: imageEmbeddingVersion,
			UpdatedAt:    nowUnix(),
			RecordCount:  repairReport.Updated,
		}); err != nil {
			return report, true, err
		}
		changed = true
	}
	return report, changed, nil
}

// mergeRebuildReport 把一次重建的统计累加到总报告。
func mergeRebuildReport(target *RebuildReport, source RebuildReport) {
	target.Total += source.Total
	target.Updated += source.Updated
	target.Skipped += source.Skipped
	target.Failed += source.Failed
}

// hasMissingEmbeddings 是否存在「有正文或有图片地址却没有向量」的记录。
func (d *Store) hasMissingEmbeddings() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, records := range d.records {
		for _, rec := range records {
			if len(rec.Embedding) == 0 && (strings.TrimSpace(rec.Content) != "" || isImageRecord(rec)) {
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
