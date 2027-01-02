package memory

// query.go 主动查询接口与表情包匹配。
//
// 聊天链不再做被动召回：人格从运行时消息拿到「与当前对话者有多少条记忆」的索引，
// 需要细节时自行用 fetch_resources 的 memory 模式按关键词检索。

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"

	"LunarSubsystem/LunarHarness/engine/vecmath"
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
// 单关键词保持「向量 0.75 + 关键词命中 0.25」的混合排序；
// 多关键词视为同一条检索意图：拼成一句做联合向量检索，再按命中关键词覆盖率给小权重加分，
// 避免逐关键词各自截断导致相关记录（只在某一个关键词下排第 5）被挤出结果。
// 嵌入不可用时退化为关键词匹配。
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
	if len(filtered) == 1 {
		return d.rank(ctx, all, filtered[0], topK), nil
	}
	joined := strings.Join(filtered, " ")
	if vector, err := d.embedQuery(ctx, joined); err == nil && len(vector) > 0 {
		return rankMultiKeywordHybrid(all, vector, filtered, topK), nil
	}
	return rankMultiKeywordCoverage(all, filtered, topK), nil
}

// keywordCoverage 返回记录正文命中的不同关键词占比（0~1）。
func keywordCoverage(content string, needles []string) float32 {
	if len(needles) == 0 {
		return 0
	}
	text := strings.ToLower(content)
	hit := 0
	for _, needle := range needles {
		if needle != "" && strings.Contains(text, needle) {
			hit++
		}
	}
	return float32(hit) / float32(len(needles))
}

// rankMultiKeywordHybrid 多关键词联合排序：联合查询向量 0.85 + 关键词覆盖率 0.15。
func rankMultiKeywordHybrid(candidates []partitionedRecord, vector []float32, keywords []string, limit int) []Entry {
	needles := make([]string, len(keywords))
	for i, keyword := range keywords {
		needles[i] = strings.ToLower(keyword)
	}
	entries := make([]Entry, 0, len(candidates))
	for _, item := range candidates {
		vecScore := float32(0)
		if len(item.Record.Embedding) == len(vector) && len(vector) > 0 {
			if sim := float32(vecmath.Cosine(vector, item.Record.Embedding)); sim >= MinSimilarity {
				vecScore = sim
			}
		}
		coverage := keywordCoverage(item.Record.Content, needles)
		if vecScore == 0 && coverage == 0 {
			continue
		}
		entries = append(entries, toEntry(item, 0.85*vecScore+0.15*coverage))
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

// rankMultiKeywordCoverage 嵌入不可用时的多关键词退化排序：按命中关键词覆盖率排序。
func rankMultiKeywordCoverage(candidates []partitionedRecord, keywords []string, limit int) []Entry {
	needles := make([]string, len(keywords))
	for i, keyword := range keywords {
		needles[i] = strings.ToLower(keyword)
	}
	entries := make([]Entry, 0, len(candidates))
	for _, item := range candidates {
		coverage := keywordCoverage(item.Record.Content, needles)
		if coverage == 0 {
			continue
		}
		entries = append(entries, toEntry(item, coverage))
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
	entries := d.rankFor(ctx, partitionCandidates(EmojiPartition, records), text, EmojiMatchTopK, true)
	if len(entries) == 0 {
		return EmojiMatch{}, nil
	}
	picked := entries[rand.Intn(len(entries))]
	return EmojiMatch{URL: picked.URL, Similarity: picked.Similarity}, nil
}

// SearchEmoji 按查询文本返回表情包结果（前端图片选择器使用）。
func (d *Store) SearchEmoji(ctx context.Context, query string, topK int) ([]Entry, error) {
	if topK <= 0 {
		topK = EmojiMatchTopK
	}
	records := d.partitionSnapshot(EmojiPartition)
	if len(records) == 0 {
		return nil, nil
	}
	return d.rankFor(ctx, partitionCandidates(EmojiPartition, records), strings.TrimSpace(query), topK, true), nil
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
	return d.rankFor(ctx, candidates, query, limit, false)
}

// rankFor 执行混合检索；plainQuery=true 时用裸查询文本嵌入（图片/表情包分区），
// 否则使用带 Instruct 前缀的查询嵌入（文本记忆分区）。
func (d *Store) rankFor(ctx context.Context, candidates []partitionedRecord, query string, limit int, plainQuery bool) []Entry {
	if limit <= 0 || len(candidates) == 0 || strings.TrimSpace(query) == "" {
		return nil
	}
	embed := d.embedQuery
	if plainQuery {
		embed = d.embedQueryPlain
	}
	if vector, err := embed(ctx, query); err == nil {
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
			if sim := float32(vecmath.Cosine(vector, item.Record.Embedding)); sim >= MinSimilarity {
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
