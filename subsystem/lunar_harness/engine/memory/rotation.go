package memory

// rotation.go 近期窗口轮转入库。
//
// 轮转管线只把「已经过价值过滤、去重合并、拆分与压缩」的最终条目交到这里：
// 本文件不做任何语义判断，只负责按用户分区原子落盘、生成向量并丢掉与既有
// 记忆逐字符重复的条目。单条长度上限在这里做最后一道硬校验，超限条目一律
// 拒绝入库（调用方应先拆分或压缩），绝不在存储层静默截断。

import (
	"context"
	"fmt"
	"strings"
)

// RotationRecord 一条准备写入远期记忆库的轮转条目。
//
// Namespace 是发言人或固定分组（即分区目录名）；Role 取 RoleUser / RoleAssistant；
// Timestamp 保留原始发言时间，<=0 时按入档时间兜底。
type RotationRecord struct {
	Namespace string `json:"namespace"`
	Role      string `json:"role,omitempty"`
	Content   string `json:"content"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

// RotationWriteReport 一轮轮转入库的结果。
type RotationWriteReport struct {
	// Written 实际写入的条目数。
	Written int `json:"written"`
	// Duplicated 因与既有记忆逐字符重复而跳过的条目数。
	Duplicated int `json:"duplicated"`
	// Rejected 因分区、角色或长度不合法而拒绝的条目数。
	Rejected int `json:"rejected"`
}

// AppendRotationRecords 把一批标准化后的记忆按用户分区写入远期记忆库。
//
// 写入规则：
//   - 分区名不合法、角色缺失、正文为空或超过 MaxRetainedRunes 的条目直接拒绝；
//   - 同一分区内与既有记忆（或本批前序条目）逐字符完全一致的内容跳过，不再重复入库；
//   - 新条目生成独立记录 ID，保留原始发言时间，并重新生成嵌入向量；
//   - 每个受影响分区只落盘一次，任一分区写失败时内存与磁盘一起回滚。
func (d *Store) AppendRotationRecords(ctx context.Context, inputs []RotationRecord) (RotationWriteReport, error) {
	var report RotationWriteReport
	if len(inputs) == 0 {
		return report, nil
	}
	type prepared struct {
		namespace string
		record    Record
	}
	batch := make([]prepared, 0, len(inputs))
	texts := make([]string, 0, len(inputs))
	for _, input := range inputs {
		namespace := strings.TrimSpace(input.Namespace)
		if !validPartitionName(namespace) {
			report.Rejected++
			continue
		}
		role := strings.TrimSpace(input.Role)
		if !validChatRole(role) {
			report.Rejected++
			continue
		}
		content := strings.TrimSpace(input.Content)
		if content == "" || len([]rune(content)) > MaxRetainedRunes {
			report.Rejected++
			continue
		}
		timestamp := input.Timestamp
		if timestamp <= 0 {
			timestamp = nowUnix()
		}
		batch = append(batch, prepared{
			namespace: namespace,
			record: Record{
				Role:      role,
				Content:   content,
				Timestamp: timestamp,
			},
		})
		texts = append(texts, content)
	}
	if len(batch) == 0 {
		return report, nil
	}
	vectors := d.embedTextsForArchive(ctx, texts)
	for i := range batch {
		batch[i].record.Embedding = vectors[i]
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return report, fmt.Errorf("记忆库未初始化")
	}
	original := d.records
	kept := make(map[string][]Record, len(d.records))
	for name, records := range d.records {
		kept[name] = records
	}
	seen := make(map[string]map[string]bool, len(batch))
	changed := make(map[string]bool, len(batch))
	for _, item := range batch {
		index := seen[item.namespace]
		if index == nil {
			index = make(map[string]bool, len(kept[item.namespace]))
			for _, rec := range kept[item.namespace] {
				index[strings.TrimSpace(rec.Content)] = true
			}
			seen[item.namespace] = index
		}
		if index[item.record.Content] {
			report.Duplicated++
			continue
		}
		item.record.ID = newRecordID()
		kept[item.namespace] = append(kept[item.namespace], item.record)
		index[item.record.Content] = true
		changed[item.namespace] = true
		report.Written++
	}
	if report.Written == 0 {
		return report, nil
	}
	d.records = kept
	for name := range changed {
		if err := d.savePartitionLocked(name); err != nil {
			d.records = original
			return RotationWriteReport{}, err
		}
	}
	for name := range changed {
		d.refreshTopicsLocked(name)
		d.invalidateImpressionLocked(name)
	}
	return report, nil
}
