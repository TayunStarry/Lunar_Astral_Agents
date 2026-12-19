package memory

// topics.go 按分区统计语义质心与话题画像。
//
// 每累计满 TopicWindowSize 条带向量的记录，取最近一个窗口求归一化质心；
// 与已有话题质心的余弦相似度达到 TopicMatchThreshold 时按样本数加权合并，
// 否则新建话题。话题关键词取自窗口正文的高频词，不依赖模型反向解码向量。
// 状态保存在记忆库根目录 memory_topics.json（小型元数据），随记录写入自动更新。

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

const (
	// TopicWindowSize 每新增多少条有效向量触发一次窗口质心计算（本地记忆规模取 100）。
	TopicWindowSize = 100
	// TopicMatchThreshold 窗口质心与既有话题质心归并的余弦阈值。
	TopicMatchThreshold = 0.72
	// TopicKeywordTop 每个话题保留的关键词数。
	TopicKeywordTop = 8
	// TopicMaxCount 单个分区保留的话题上限。
	TopicMaxCount  = 64
	topicsFileName = "memory_topics.json"
)

// TopicCentroid 单个话题质心。
type TopicCentroid struct {
	ID        string    `json:"id"`
	Centroid  []float32 `json:"centroid"`
	Samples   int       `json:"samples"`
	Keywords  []string  `json:"keywords,omitempty"`
	UpdatedAt int64     `json:"updated_at"`
}

// PartitionTopics 单个分区的话题统计状态。
type PartitionTopics struct {
	Partition      string          `json:"partition"`
	Model          string          `json:"model"`
	Dim            int             `json:"dim"`
	ComputedBucket int             `json:"computed_bucket"`
	UpdatedAt      int64           `json:"updated_at"`
	Topics         []TopicCentroid `json:"topics,omitempty"`
}

// topicState 记忆库全部话题状态。
type topicState struct {
	Model      string                      `json:"model"`
	Partitions map[string]*PartitionTopics `json:"partitions"`
}

func newTopicState(model string) *topicState {
	return &topicState{Model: model, Partitions: make(map[string]*PartitionTopics)}
}

// GetTopicProfile 返回指定分区的话题画像副本（供外部查询）。
func (d *Store) GetTopicProfile(partition string) (*PartitionTopics, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.topics == nil {
		return nil, false
	}
	pt, ok := d.topics.Partitions[partition]
	if !ok || pt == nil {
		return nil, false
	}
	copied := &PartitionTopics{
		Partition:      pt.Partition,
		Model:          pt.Model,
		Dim:            pt.Dim,
		ComputedBucket: pt.ComputedBucket,
		UpdatedAt:      pt.UpdatedAt,
		Topics:         make([]TopicCentroid, len(pt.Topics)),
	}
	for i, topic := range pt.Topics {
		copied.Topics[i] = TopicCentroid{
			ID:        topic.ID,
			Centroid:  append([]float32(nil), topic.Centroid...),
			Samples:   topic.Samples,
			Keywords:  append([]string(nil), topic.Keywords...),
			UpdatedAt: topic.UpdatedAt,
		}
	}
	return copied, true
}

func (d *Store) loadTopicsLocked() {
	model := currentEmbeddingModel()
	d.topics = newTopicState(model)
	path := filepath.Join(d.baseDir, topicsFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var state topicState
	if err := json.Unmarshal(raw, &state); err != nil || state.Model == "" {
		logger.Warn("FileManager", "[记忆] 话题质心文件损坏，将重新计算: %v", err)
		return
	}
	if state.Partitions == nil {
		state.Partitions = make(map[string]*PartitionTopics)
	}
	if state.Model != model {
		logger.Info("LunarHarness", "[记忆] 嵌入模型已切换（%s → %s），话题质心将重建", state.Model, model)
		return
	}
	d.topics = &state
}

func (d *Store) saveTopicsLocked() error {
	if d.topics == nil {
		return nil
	}
	return writeJSONFile(filepath.Join(d.baseDir, topicsFileName), d.topics)
}

// refreshTopicsLocked 在分区记录变化后检查是否跨过窗口阈值。
// 子分区排除表情包；记录数不足窗口或未跨桶时不做事。
func (d *Store) refreshTopicsLocked(partition string) {
	if partition == "" || partition == EmojiPartition || partition == UnclassifiedPartition {
		return
	}
	if d.topics == nil {
		d.topics = newTopicState(currentEmbeddingModel())
	}
	if d.topics.Model != currentEmbeddingModel() {
		d.topics = newTopicState(currentEmbeddingModel())
	}
	records := d.records[partition]
	embedded := make([]Record, 0, len(records))
	for _, rec := range records {
		if strings.TrimSpace(rec.Content) != "" && len(rec.Embedding) > 0 {
			embedded = append(embedded, rec)
		}
	}
	bucket := len(embedded) / TopicWindowSize
	pt := d.topics.Partitions[partition]
	if pt == nil {
		pt = &PartitionTopics{Partition: partition, Model: currentEmbeddingModel()}
		d.topics.Partitions[partition] = pt
	}
	if bucket <= pt.ComputedBucket {
		return
	}
	window := embedded[len(embedded)-TopicWindowSize:]
	centroid, dim := meanNormalized(window)
	if dim == 0 {
		return
	}
	pt.Dim = dim
	pt.Model = currentEmbeddingModel()
	pt.ComputedBucket = bucket
	pt.UpdatedAt = nowUnix()
	pt.mergeWindow(centroid, window)
	if err := d.saveTopicsLocked(); err != nil {
		logger.Warn("FileManager", "[记忆] 分区 %s 话题质心落盘失败: %v", partition, err)
	}
}

// mergeWindow 将新窗口质心并入最近话题，或创建新话题。
func (p *PartitionTopics) mergeWindow(centroid []float32, window []Record) {
	keywords := topKeywords(window, TopicKeywordTop)
	best := -1
	bestSim := float32(0)
	for i := range p.Topics {
		if len(p.Topics[i].Centroid) != len(centroid) {
			continue
		}
		if sim := cosine(centroid, p.Topics[i].Centroid); sim > bestSim {
			bestSim = sim
			best = i
		}
	}
	now := nowUnix()
	if best >= 0 && bestSim >= TopicMatchThreshold {
		topic := &p.Topics[best]
		oldWeight := topic.Samples
		if oldWeight <= 0 {
			oldWeight = len(window)
		}
		merged := make([]float32, len(centroid))
		for i := range centroid {
			merged[i] = topic.Centroid[i]*float32(oldWeight) + centroid[i]*float32(len(window))
		}
		normalizeVec(merged)
		topic.Centroid = merged
		topic.Samples += len(window)
		topic.Keywords = mergeKeywords(topic.Keywords, keywords, TopicKeywordTop)
		topic.UpdatedAt = now
	} else {
		p.Topics = append(p.Topics, TopicCentroid{
			ID:        newRecordID(),
			Centroid:  centroid,
			Samples:   len(window),
			Keywords:  keywords,
			UpdatedAt: now,
		})
	}
	if len(p.Topics) > TopicMaxCount {
		sort.SliceStable(p.Topics, func(i, j int) bool {
			if p.Topics[i].Samples != p.Topics[j].Samples {
				return p.Topics[i].Samples > p.Topics[j].Samples
			}
			return p.Topics[i].UpdatedAt > p.Topics[j].UpdatedAt
		})
		p.Topics = p.Topics[:TopicMaxCount]
	}
}

func meanNormalized(records []Record) ([]float32, int) {
	dim := 0
	for _, rec := range records {
		if len(rec.Embedding) > dim {
			dim = len(rec.Embedding)
		}
	}
	if dim == 0 {
		return nil, 0
	}
	sum := make([]float64, dim)
	used := 0
	for _, rec := range records {
		if len(rec.Embedding) != dim {
			continue
		}
		norm := 0.0
		for _, v := range rec.Embedding {
			norm += float64(v) * float64(v)
		}
		if norm <= 1e-12 {
			continue
		}
		inv := 1 / math.Sqrt(norm)
		for i, v := range rec.Embedding {
			sum[i] += float64(v) * inv
		}
		used++
	}
	if used == 0 {
		return nil, 0
	}
	out := make([]float32, dim)
	for i, v := range sum {
		out[i] = float32(v)
	}
	if !normalizeVec(out) {
		return nil, 0
	}
	return out, dim
}

func normalizeVec(v []float32) bool {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum <= 1e-12 {
		return false
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return true
}

func mergeKeywords(old, fresh []string, limit int) []string {
	seen := make(map[string]bool, len(old)+len(fresh))
	out := make([]string, 0, limit)
	for _, word := range old {
		if word != "" && !seen[word] {
			seen[word] = true
			out = append(out, word)
		}
	}
	for _, word := range fresh {
		if len(out) >= limit {
			break
		}
		if word != "" && !seen[word] {
			seen[word] = true
			out = append(out, word)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

var topicStopwords = map[string]bool{
	"的": true, "了": true, "是": true, "我": true, "你": true, "他": true, "她": true,
	"在": true, "和": true, "就": true, "都": true, "也": true, "不": true, "有": true,
	"这": true, "那": true, "一个": true, "我们": true, "你们": true, "他们": true,
	"什么": true, "怎么": true, "可以": true, "这个": true, "那个": true, "还是": true,
	"the": true, "and": true, "for": true, "you": true, "that": true, "this": true,
	"with": true, "have": true, "from": true, "are": true, "was": true, "not": true,
}

// topKeywords 从窗口正文提取高频词：英文/数字按整词，连续中文按二元组统计。
func topKeywords(records []Record, limit int) []string {
	counts := make(map[string]int)
	for _, rec := range records {
		for _, token := range splitTopicTokens(rec.Content) {
			if token == "" || topicStopwords[token] {
				continue
			}
			counts[token]++
		}
	}
	type kv struct {
		word  string
		count int
	}
	list := make([]kv, 0, len(counts))
	for word, count := range counts {
		list = append(list, kv{word: word, count: count})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].word < list[j].word
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, item.word)
	}
	return out
}

func splitTopicTokens(text string) []string {
	var out []string
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		cjk := false
		for _, r := range run {
			if unicode.Is(unicode.Han, r) {
				cjk = true
				break
			}
		}
		if cjk {
			if len(run) == 1 {
				out = append(out, string(run))
			} else {
				for i := 0; i+1 < len(run); i++ {
					out = append(out, string(run[i:i+2]))
				}
			}
		} else if len(run) >= 2 {
			out = append(out, strings.ToLower(string(run)))
		}
		run = run[:0]
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// resetAndRefreshTopicsLocked 记录内容或向量被改写/删除后，清掉该分区旧质心并按当前窗口重建。
func (d *Store) resetAndRefreshTopicsLocked(partition string) {
	if d.topics == nil {
		d.topics = newTopicState(currentEmbeddingModel())
	}
	delete(d.topics.Partitions, partition)
	d.refreshTopicsLocked(partition)
	if err := d.saveTopicsLocked(); err != nil {
		logger.Warn("FileManager", "[记忆] 分区 %s 话题质心落盘失败: %v", partition, err)
	}
}

// rebuildTopicsLocked 按当前记录向量全量重建话题质心（嵌入模型切换或重建后调用）。
func (d *Store) rebuildTopicsLocked() error {
	d.topics = newTopicState(currentEmbeddingModel())
	names := make([]string, 0, len(d.records))
	for name := range d.records {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		d.refreshTopicsLocked(name)
	}
	return d.saveTopicsLocked()
}

// String 供调试输出分区话题摘要。
func (p *PartitionTopics) String() string {
	return fmt.Sprintf("%s(%d topics, bucket=%d)", p.Partition, len(p.Topics), p.ComputedBucket)
}
