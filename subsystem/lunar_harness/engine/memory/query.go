package memory

// query.go 主动查询接口与表情包匹配。
//
// 聊天链不再做被动召回：人格从运行时消息拿到「与当前对话者有多少条记忆」的索引，
// 需要细节时自行用 fetch_resources 的 memory 模式按关键词检索。

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
)

// SpeakerMemoryStat 返回某位发言人在记忆库里的累计情况。
//
// 只统计聊天分区里带有效角色、正文非空的记录；分区不存在或没有记录时 ok=false。
// 供人格运行时消息给出「之前与对方有多少条对话」的索引，不返回任何正文。
func (d *Store) SpeakerMemoryStat(speaker string) (SpeakerMemory, bool) {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return SpeakerMemory{}, false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.initialized {
		return SpeakerMemory{}, false
	}
	var stat SpeakerMemory
	for _, rec := range d.records[speaker] {
		if strings.TrimSpace(rec.Content) == "" || !validChatRole(rec.Role) {
			continue
		}
		stat.Records++
		// 分区按入档顺序追加，最后一条有效记录就是最近一次对话；
		// 不用 max，避免旧的“入档时间”压过新记录的“发言时间”。
		stat.LastTimestamp = rec.Timestamp
	}
	return stat, stat.Records > 0
}

// QueryAssociativeMemory 联想记忆查询。
//
// 向量相似度与关键词命中同时参与排序（向量为主、关键词加权）；
// 嵌入不可用时退化为纯关键词匹配。总额度均分到各条关键词，结果按记录 ID 去重。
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
		entries := d.rank(ctx, all, keyword, limit)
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

// rank 对候选记录按查询文本排序：向量相似度与关键词命中混合打分；
// 嵌入不可用时退回关键词匹配。
func (d *Store) rank(ctx context.Context, candidates []partitionedRecord, query string, limit int) []Entry {
	if limit <= 0 || len(candidates) == 0 || strings.TrimSpace(query) == "" {
		return nil
	}
	if vector, err := d.embedQuery(ctx, query); err == nil {
		return rankHybrid(candidates, vector, query, limit)
	}
	return rankByKeyword(candidates, query, limit)
}

// rankHybrid 混合检索：向量为主（0.75），关键词命中为辅（0.25）。
// 向量维度不匹配（旧模型残留）或低于 MinSimilarity 时向量项记 0，仅保留关键词信号。
func rankHybrid(candidates []partitionedRecord, vector []float32, query string, limit int) []Entry {
	needle := strings.ToLower(strings.TrimSpace(query))
	entries := make([]Entry, 0, len(candidates))
	for _, item := range candidates {
		vecScore := float32(0)
		if len(item.Record.Embedding) == len(vector) && len(vector) > 0 {
			if sim := cosine(vector, item.Record.Embedding); sim >= MinSimilarity {
				vecScore = sim
			}
		}
		kwCount := 0
		if needle != "" {
			kwCount = strings.Count(strings.ToLower(item.Record.Content), needle)
		}
		if vecScore == 0 && kwCount == 0 {
			continue
		}
		kwNorm := float32(kwCount)
		if kwNorm > 3 {
			kwNorm = 3
		}
		kwNorm /= 3
		score := 0.75*vecScore + 0.25*kwNorm
		entries = append(entries, toEntry(item, score))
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
