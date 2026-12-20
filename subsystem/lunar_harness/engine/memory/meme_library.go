package memory

// meme_library.go 表情包库的抽样打分与末尾淘汰。
//
// 打分只用「抽样记忆向量命中率 + 画幅/体积质量」两项：命中率说明这张图
// 是否真的会被人想起，质量说明本体是否适合继续留在库里。
// 淘汰只清理评分断档明显的尾部，单次不超过整库的 30%。

import (
	"math"
	"math/rand"
	"os"
	"sort"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/vecmath"
)

// SampleChatEmbeddings 随机抽取记忆向量，优先使用对话记忆（非固定分组）。
func (d *Store) SampleChatEmbeddings(limit int) [][]float32 {
	if limit <= 0 {
		limit = MemeTrimSampleSize
	}
	grouped := map[string]bool{
		GroupWatch: true, GroupCreative: true, GroupStoryboard: true,
		GroupForum: true, GroupDiary: true, EmojiPartition: true,
	}
	snapshot := d.allSnapshot()
	chat := make([][]float32, 0, 256)
	other := make([][]float32, 0, 256)
	for name, records := range snapshot {
		if name == EmojiPartition {
			continue
		}
		for _, rec := range records {
			if len(rec.Embedding) == 0 {
				continue
			}
			if grouped[name] {
				other = append(other, rec.Embedding)
			} else {
				chat = append(chat, rec.Embedding)
			}
		}
	}
	rand.Shuffle(len(chat), func(i, j int) { chat[i], chat[j] = chat[j], chat[i] })
	rand.Shuffle(len(other), func(i, j int) { other[i], other[j] = other[j], other[i] })
	// 对话记忆优先占满配额，不足部分才用固定分组记忆补齐
	if len(chat) > limit {
		chat = chat[:limit]
	}
	out := make([][]float32, 0, limit)
	out = append(out, chat...)
	if remain := limit - len(out); remain > 0 {
		if len(other) > remain {
			other = other[:remain]
		}
		out = append(out, other...)
	}
	return out
}

// EmojiLibrarySize 返回表情包库当前记录数。
func (d *Store) EmojiLibrarySize() int {
	return len(d.partitionSnapshot(EmojiPartition))
}

// ScoreEmojiLibrary 用抽样记忆向量给整库表情包打分。
func (d *Store) ScoreEmojiLibrary(samples [][]float32) []EmojiScore {
	records := d.partitionSnapshot(EmojiPartition)
	out := make([]EmojiScore, 0, len(records))
	for _, rec := range records {
		score := EmojiScore{ID: rec.ID, URL: rec.URL}
		if len(rec.Embedding) > 0 {
			for _, vec := range samples {
				if len(vec) != len(rec.Embedding) {
					continue
				}
				if float32(vecmath.Cosine(vec, rec.Embedding)) >= memeHitThreshold {
					score.HitCount++
				}
			}
		}
		score.HitRate = float32(math.Min(float64(score.HitCount)/memeHitSaturation, 1))
		oversized := false
		if info, err := d.EmojiAssetInfo(emojiRelFromURL(rec.URL)); err == nil {
			score.Animated = info.Animated
			score.Width = info.Width
			score.Height = info.Height
			score.SizeBytes = info.SizeBytes
			score.Quality = EmojiQuality(info)
			oversized = EmojiOversized(info)
		} else {
			// 本体缺失的记录按「无从判断」处理：质量给 0，交由末尾淘汰优先清理
			score.Quality = 0
			oversized = true
		}
		score.Score = 0.6*score.HitRate + 0.4*score.Quality
		if oversized {
			// 体积或画幅超过硬上限：无论命中率多高都压到最低档
			score.Score = float32(math.Min(float64(score.Score), 0.10))
		}
		out = append(out, score)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// PlanMemeTrim 生成末尾淘汰方案：只清理评分断档极低的尾部，且不超过 30%。
func PlanMemeTrim(scores []EmojiScore) MemeTrimPlan {
	plan := MemeTrimPlan{LibrarySize: len(scores)}
	if len(scores) < MemeTrimMinLibrary {
		plan.BelowMinLibrary = true
		return plan
	}
	sorted := make([]EmojiScore, len(scores))
	copy(sorted, scores)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Score < sorted[j].Score })

	below := 0
	for below < len(sorted) && sorted[below].Score < MemeTrimScoreFloor {
		below++
	}
	if below == 0 {
		return plan
	}

	// 在「低于底线」的尾部里找最大相对断档，断档之上的一律保留。
	gapIdx, bestGap := -1, 0.0
	consider := func(i int) {
		if i < 0 || i+1 >= len(sorted) {
			return
		}
		cur := float64(sorted[i].Score)
		next := float64(sorted[i+1].Score)
		gap := (next - cur) / math.Max(cur, 0.01)
		if gap > bestGap {
			bestGap = gap
			gapIdx = i
		}
	}
	for i := 0; i+1 < below; i++ {
		consider(i)
	}
	consider(below - 1)
	if gapIdx < 0 || bestGap < MemeTrimGapRatio {
		// 没有明显断档：视为整体水平均匀，不做任何淘汰
		return plan
	}

	removals := sorted[:gapIdx+1]
	maxRemove := int(float64(len(scores)) * MemeTrimMaxRemoveRatio)
	if maxRemove <= 0 {
		return plan
	}
	if len(removals) > maxRemove {
		removals = removals[:maxRemove]
	}
	plan.Removals = removals
	return plan
}

// ApplyMemeTrim 执行淘汰：删除记忆库引用与表情包本体。
func (d *Store) ApplyMemeTrim(removals []EmojiScore) (int, error) {
	if len(removals) == 0 {
		return 0, nil
	}
	drop := make(map[string]bool, len(removals))
	for _, item := range removals {
		if item.ID != "" {
			drop[item.ID] = true
		}
	}
	d.mu.Lock()
	records := d.records[EmojiPartition]
	kept := make([]Record, 0, len(records))
	removedURLs := make([]string, 0, len(drop))
	for _, rec := range records {
		if drop[rec.ID] {
			removedURLs = append(removedURLs, rec.URL)
			continue
		}
		kept = append(kept, rec)
	}
	if len(kept) == len(records) {
		d.mu.Unlock()
		return 0, nil
	}
	d.records[EmojiPartition] = kept
	if err := d.savePartitionLocked(EmojiPartition); err != nil {
		d.records[EmojiPartition] = records
		d.mu.Unlock()
		return 0, err
	}
	d.mu.Unlock()

	for _, url := range removedURLs {
		rel := emojiRelFromURL(url)
		if rel == "" || d.emojiRelReferenced(rel) {
			continue
		}
		abs, ok := emojiURLAbs(url)
		if !ok {
			continue
		}
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			logger.Warn("记忆库", "删除表情包本体失败: %s: %v", rel, err)
		}
	}
	return len(records) - len(kept), nil
}
