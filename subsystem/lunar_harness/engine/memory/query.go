package memory

// query.go 两个查询接口与表情包匹配。

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
)

// Recall 一轮聊天 RAG 三段召回。
//
// 发言者专属：本轮最后一个发言者的分区；
// 应答者专属：本轮应答人格自己的分区，只取 RoleAssistant 的记录；
// 全局共享：其余分区按剩余额度补足。
// 三段共用 RecallTotalBudget；结果按语义相关度降序，不做时间重排；
// 向量相似度低于 RecallMinSimilarity 的记录不进入结果。
func (d *Store) Recall(ctx context.Context, request RecallRequest) (RecallResult, error) {
	var result RecallResult
	if !d.Ready() {
		return result, fmt.Errorf("记忆库未初始化")
	}
	query := strings.TrimSpace(request.Query)
	if query == "" {
		return result, nil
	}
	speaker := strings.TrimSpace(request.Speaker)
	persona := strings.TrimSpace(request.Persona)

	used := make(map[string]bool)
	remaining := RecallTotalBudget

	if speaker != "" && remaining > 0 {
		limit := RecallSpeakerLimit
		if limit > remaining {
			limit = remaining
		}
		entries := d.rank(ctx, partitionCandidates(speaker, d.partitionSnapshot(speaker)), query, limit)
		result.Speaker = entries
		for _, entry := range entries {
			used[entry.ID] = true
		}
		remaining -= len(entries)
	}

	if persona != "" && remaining > 0 {
		limit := RecallPersonaLimit
		if limit > remaining {
			limit = remaining
		}
		entries := d.rank(ctx, roleCandidates(persona, d.partitionSnapshot(persona), RoleAssistant), query, limit)
		result.Persona = entries
		for _, entry := range entries {
			used[entry.ID] = true
		}
		remaining -= len(entries)
	}

	if remaining > 0 {
		candidates := make([]partitionedRecord, 0)
		for name, records := range d.allSnapshot() {
			if name == EmojiPartition {
				continue
			}
			for _, rec := range records {
				if used[rec.ID] {
					continue
				}
				candidates = append(candidates, partitionedRecord{Partition: name, Record: rec})
			}
		}
		result.Global = d.rank(ctx, candidates, query, remaining)
	}
	return result, nil
}

// QueryAssociativeMemory 联想记忆查询。
//
// 简单关键词走关键词匹配，复杂语句走向量相似度；
// 总额度均分到各条关键词，结果按记录 ID 去重。
func (d *Store) QueryAssociativeMemory(ctx context.Context, keywords []string, topK int) ([]Entry, error) {
	if topK <= 0 {
		topK = TopKDefault
	}
	if !d.Ready() {
		return nil, fmt.Errorf("记忆库未初始化")
	}
	filtered := make([]string, 0, len(keywords))
	for _, keyword := range keywords {
		if trimmed := strings.TrimSpace(keyword); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	all := d.allCandidates()
	quota := topK / len(filtered)
	if quota <= 0 {
		quota = 1
	}
	used := make(map[string]bool)
	out := make([]Entry, 0, topK)
	for index, keyword := range filtered {
		limit := quota
		if index == 0 {
			// 余数给第一条，避免总额度被整除丢弃。
			limit += topK - quota*len(filtered)
		}
		var entries []Entry
		if isSimpleKeyword(keyword) {
			entries = rankByKeyword(all, keyword, limit)
		} else {
			entries = d.rank(ctx, all, keyword, limit)
		}
		for _, entry := range entries {
			if used[entry.ID] {
				continue
			}
			used[entry.ID] = true
			out = append(out, entry)
		}
	}
	return out, nil
}

// MatchEmotionToEmoji 用月华回复原文匹配表情包：取语义最相关前 5 张后随机返回 1 张。
func (d *Store) MatchEmotionToEmoji(ctx context.Context, emotion string) (EmojiMatch, error) {
	text := strings.TrimSpace(emotion)
	if text == "" {
		return EmojiMatch{}, nil
	}
	records := d.partitionSnapshot(EmojiPartition)
	if len(records) == 0 {
		return EmojiMatch{}, nil
	}
	entries := d.rank(ctx, partitionCandidates(EmojiPartition, records), text, EmojiCandidateTopK)
	if len(entries) == 0 {
		return EmojiMatch{}, nil
	}
	picked := entries[rand.Intn(len(entries))]
	return EmojiMatch{URL: picked.URL, Description: picked.Content, Similarity: picked.Similarity}, nil
}

// SearchEmoji 按查询文本返回表情包候选（前端图片选择器使用）。
func (d *Store) SearchEmoji(ctx context.Context, query string, topK int) ([]Entry, error) {
	if topK <= 0 {
		topK = EmojiCandidateTopK
	}
	records := d.partitionSnapshot(EmojiPartition)
	if len(records) == 0 {
		return nil, nil
	}
	return d.rank(ctx, partitionCandidates(EmojiPartition, records), strings.TrimSpace(query), topK), nil
}

// SingleUserContextMemory 单角色上下文记忆。
//
// 只在 userName 对应的分区内检索，不跨用户域、不夹带远期全局记忆；
// topK<=0 时取 SingleUserTopKDefault；
// 结果按语义相关度排序后，再按时间升序输出，便于直接拼进上下文。
func (d *Store) SingleUserContextMemory(ctx context.Context, userName, query string, topK int) ([]Entry, error) {
	if topK <= 0 {
		topK = SingleUserTopKDefault
	}
	if !d.Ready() {
		return nil, fmt.Errorf("记忆库未初始化")
	}
	partition := strings.TrimSpace(userName)
	if partition == "" {
		return nil, fmt.Errorf("用户名不能为空")
	}
	records := d.partitionSnapshot(partition)
	if len(records) == 0 {
		return nil, nil
	}
	entries := d.rank(ctx, partitionCandidates(partition, records), strings.TrimSpace(query), topK)
	sortEntriesByTime(entries)
	return entries, nil
}

// ==== 内部工具 ====

// partitionCandidates 把某个分区目录下的记录包装成排序单元。
func partitionCandidates(partition string, records []Record) []partitionedRecord {
	out := make([]partitionedRecord, 0, len(records))
	for _, rec := range records {
		out = append(out, partitionedRecord{Partition: partition, Record: rec})
	}
	return out
}

// roleCandidates 只保留指定角色的记录。
func roleCandidates(partition string, records []Record, role string) []partitionedRecord {
	out := make([]partitionedRecord, 0, len(records))
	for _, rec := range records {
		if rec.Role != role {
			continue
		}
		out = append(out, partitionedRecord{Partition: partition, Record: rec})
	}
	return out
}

// rank 对候选记录按查询文本排序：优先向量相似度，嵌入不可用时退回关键词匹配。
func (d *Store) rank(ctx context.Context, candidates []partitionedRecord, query string, limit int) []Entry {
	if limit <= 0 || len(candidates) == 0 || strings.TrimSpace(query) == "" {
		return nil
	}
	if vector, err := d.embedQuery(ctx, query); err == nil {
		return rankByVector(candidates, vector, limit)
	}
	return rankByKeyword(candidates, query, limit)
}

// rankByVector 按余弦相似度降序取前 limit 条；低于 RecallMinSimilarity 的丢弃。
func rankByVector(candidates []partitionedRecord, vector []float32, limit int) []Entry {
	entries := make([]Entry, 0, len(candidates))
	for _, item := range candidates {
		if len(item.Record.Embedding) == 0 {
			continue
		}
		similarity := cosine(vector, item.Record.Embedding)
		if similarity < RecallMinSimilarity {
			continue
		}
		entries = append(entries, toEntry(item, similarity))
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Similarity != entries[j].Similarity {
			return entries[i].Similarity > entries[j].Similarity
		}
		return entries[i].ID < entries[j].ID
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries
}

// rankByKeyword 关键词命中（正文包含关键词），命中次数高者优先。
func rankByKeyword(candidates []partitionedRecord, keyword string, limit int) []Entry {
	needle := strings.ToLower(strings.TrimSpace(keyword))
	if needle == "" {
		return nil
	}
	entries := make([]Entry, 0, len(candidates))
	for _, item := range candidates {
		haystack := strings.ToLower(item.Record.Content)
		count := strings.Count(haystack, needle)
		if count == 0 {
			continue
		}
		entries = append(entries, toEntry(item, float32(count)))
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Similarity != entries[j].Similarity {
			return entries[i].Similarity > entries[j].Similarity
		}
		return entries[i].ID < entries[j].ID
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries
}

// isSimpleKeyword 简单关键词判定：长度不超过 12 且不含句读。
func isSimpleKeyword(keyword string) bool {
	if len([]rune(keyword)) > keywordQueryRunes {
		return false
	}
	return !strings.ContainsAny(keyword, "。！？，,.!?;；\n")
}

// toEntry 记录转检索条目；归属取自记录所在的分区目录。
func toEntry(item partitionedRecord, score float32) Entry {
	return Entry{
		ID:         item.Record.ID,
		Namespace:  item.Partition,
		Role:       item.Record.Role,
		Content:    item.Record.Content,
		URL:        item.Record.URL,
		Timestamp:  item.Record.Timestamp,
		Similarity: score,
	}
}

// sortEntriesByTime 按时间升序；时间未知的排末，同时间按 ID 稳定排序。
func sortEntriesByTime(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		aUnknown := entries[i].Timestamp <= 0
		bUnknown := entries[j].Timestamp <= 0
		if aUnknown != bUnknown {
			return !aUnknown
		}
		if entries[i].Timestamp != entries[j].Timestamp {
			return entries[i].Timestamp < entries[j].Timestamp
		}
		return entries[i].ID < entries[j].ID
	})
}

// allCandidates 展平全部记录，并带上各自所在的分区目录名。
func (d *Store) allCandidates() []partitionedRecord {
	snapshot := d.allSnapshot()
	out := make([]partitionedRecord, 0)
	for name, records := range snapshot {
		out = append(out, partitionCandidates(name, records)...)
	}
	return out
}

// cosine 余弦相似度。
func cosine(a, b []float32) float32 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for index := range a {
		dot += float64(a[index]) * float64(b[index])
		normA += float64(a[index]) * float64(a[index])
		normB += float64(b[index]) * float64(b[index])
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(normA) * math.Sqrt(normB)))
}
