package memory

// meme_trim.go 模因剪裁：表情包候选登记、评分与末尾淘汰。
//
// 职责分工：
//   本文件只提供记忆库侧的原子能力（候选落盘 / 读取 / 评分 / 淘汰落盘），
//   视觉解读与「是否入库」的编排在生活链（chain/life）完成。
//
// 表情包本体统一存放在 EmojiFolderRel 目录，不允许散落到图片区根目录。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"

	"golang.org/x/image/webp"
)

const (
	// EmojiFolderRel 表情包本体目录（相对 LocalDir）。
	EmojiFolderRel = "multimedia/memory/表情包"
	// emojiCandidateFile 候选队列文件名（记忆库根目录下的运行状态，不属于任何分区）。
	emojiCandidateFile = "emoji_candidates.json"

	// MemeTrimSampleSize 每轮模因剪裁随机抽取的记忆向量数。
	MemeTrimSampleSize = 1000
	// MemeTrimMinLibrary 表情包库低于此规模时只处理新增入库、不执行清理。
	MemeTrimMinLibrary = 60
	// MemeTrimMaxRemoveRatio 单次淘汰数量上限（占整体表情包库比例）。
	MemeTrimMaxRemoveRatio = 0.30
	// MemeTrimScoreFloor 低于该分数才具备淘汰资格（命中率过低 / 体积或画幅过大）。
	MemeTrimScoreFloor = 0.45
	// MemeTrimGapRatio 末尾淘汰所需的评分断档比例：断档后的分数至少高出这么多。
	MemeTrimGapRatio = 0.25

	// memeHitThreshold 记忆向量与该表情包向量视为「命中」的余弦阈值。
	memeHitThreshold = 0.62
	// memeHitSaturation 命中数达到该值即视为满命中率。
	memeHitSaturation = 3
	// memeAdmitSimilarity 新候选与既有记忆的最近邻相似度下限；更低视为无价值不入库。
	memeAdmitSimilarity = 0.45
)

// 静态图与多帧图的两套判定标准（画幅、体积）。
// 多帧图（GIF / 动图 WebP / APNG）不套用静态图标准。
const (
	// staticWarnSide 静态图长边警戒值（像素）
	staticWarnSide = 640
	// staticHardSide 静态图长边硬上限（像素）
	staticHardSide = 1280
	// staticWarnBytes 静态图体积警戒值
	staticWarnBytes = 512 << 10
	// staticHardBytes 静态图体积硬上限
	staticHardBytes = 2 << 20

	// animatedWarnSide 多帧图长边警戒值
	animatedWarnSide = 960
	// animatedHardSide 多帧图长边硬上限
	animatedHardSide = 1600
	// animatedWarnBytes 多帧图体积警戒值
	animatedWarnBytes = 3 << 20
	// animatedHardBytes 多帧图体积硬上限
	animatedHardBytes = 12 << 20
)

// EmojiCandidate 待入库的表情包候选。
type EmojiCandidate struct {
	// ID 候选标识
	ID string `json:"id"`
	// Rel 本体相对 LocalDir 的路径（位于表情包目录）
	Rel string `json:"rel"`
	// Source 来源说明（如 chat-image）
	Source string `json:"source,omitempty"`
	// Timestamp 登记时间
	Timestamp int64 `json:"timestamp"`
}

// EmojiAssetInfo 表情包本体元信息。
type EmojiAssetInfo struct {
	// Rel 相对 LocalDir 的路径
	Rel string
	// Animated 是否多帧图
	Animated bool
	// Width / Height 像素画幅
	Width  int
	Height int
	// SizeBytes 文件体积
	SizeBytes int64
}

// EmojiScore 单张表情包的评分结果。
type EmojiScore struct {
	// ID 记录标识
	ID string `json:"id"`
	// URL 前端访问地址
	URL string `json:"url"`
	// HitCount 抽样记忆向量中的命中数
	HitCount int `json:"hit_count"`
	// HitRate 归一化命中率（0~1）
	HitRate float32 `json:"hit_rate"`
	// Animated 是否多帧图
	Animated bool `json:"animated"`
	// Width / Height 像素画幅
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// SizeBytes 文件体积
	SizeBytes int64 `json:"size_bytes"`
	// Quality 画幅与体积的综合质量（0~1）
	Quality float32 `json:"quality"`
	// Score 综合分数
	Score float32 `json:"score"`
}

// MemeTrimPlan 末尾淘汰方案。
type MemeTrimPlan struct {
	// LibrarySize 表情包库总量
	LibrarySize int `json:"library_size"`
	// BelowMinLibrary 是否因规模不足而跳过清理
	BelowMinLibrary bool `json:"below_min_library"`
	// Removals 本次淘汰的记录（按分数从低到高）
	Removals []EmojiScore `json:"removals"`
}

// emojiCandidateMu 候选队列文件的串行保护（文件很小，读写都走这一次锁）。
var emojiCandidateMu sync.Mutex

// emojiRelFromURL 把前端地址还原成相对 LocalDir 的路径。
func emojiRelFromURL(rawURL string) string {
	const prefix = "/file/read/"
	rel := strings.TrimSpace(rawURL)
	if strings.HasPrefix(rel, prefix) {
		rel = rel[len(prefix):]
	}
	return filepath.ToSlash(strings.TrimPrefix(rel, "/"))
}

// emojiURLAbs 把表情包地址解析成本地绝对路径。
func emojiURLAbs(rawURL string) (string, bool) {
	rel := emojiRelFromURL(rawURL)
	if rel == "" || !strings.HasPrefix(filepath.ToSlash(rel), EmojiFolderRel+"/") {
		return "", false
	}
	return filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel)), true
}

// readEmojiCandidates 读取候选队列；文件缺失或损坏都按空队列处理。
func readEmojiCandidates(baseDir string) []EmojiCandidate {
	raw, err := os.ReadFile(filepath.Join(baseDir, emojiCandidateFile))
	if err != nil {
		return nil
	}
	var list []EmojiCandidate
	if err := json.Unmarshal(raw, &list); err != nil {
		logger.Warn("记忆库", "解析表情包候选队列失败: %v", err)
		return nil
	}
	return list
}

// writeEmojiCandidates 原子写入候选队列。
func writeEmojiCandidates(baseDir string, list []EmojiCandidate) error {
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		return fmt.Errorf("创建记忆库目录失败: %w", err)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化表情包候选队列失败: %w", err)
	}
	path := filepath.Join(baseDir, emojiCandidateFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return fmt.Errorf("写入表情包候选队列失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换表情包候选队列失败: %w", err)
	}
	return nil
}

// ListEmojiCandidates 读取候选队列（只读副本）。
func (d *Store) ListEmojiCandidates() []EmojiCandidate {
	emojiCandidateMu.Lock()
	defer emojiCandidateMu.Unlock()
	list := readEmojiCandidates(d.baseDir)
	out := make([]EmojiCandidate, len(list))
	copy(out, list)
	return out
}

// AddEmojiCandidate 把一个已落盘的聊天图片登记为表情包候选。
//
// 图片本体复制到表情包目录（内容寻址命名），只登记候选、不写入记忆分区；
// 真正的判定入库在模因剪裁阶段完成。
func (d *Store) AddEmojiCandidate(srcAbs, source string) (string, error) {
	srcAbs = strings.TrimSpace(srcAbs)
	if srcAbs == "" {
		return "", fmt.Errorf("候选图片来源为空")
	}
	data, err := os.ReadFile(srcAbs)
	if err != nil {
		return "", fmt.Errorf("读取候选图片失败: %w", err)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("候选图片内容为空")
	}
	ext := strings.ToLower(filepath.Ext(srcAbs))
	if ext == "" {
		ext = ".png"
	}
	sum := sha256.Sum256(data)
	rel := fmt.Sprintf("%s/%s%s", EmojiFolderRel, hex.EncodeToString(sum[:8]), ext)
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
		return "", fmt.Errorf("创建表情包目录失败: %w", err)
	}
	if _, statErr := os.Stat(abs); os.IsNotExist(statErr) {
		if err := os.WriteFile(abs, data, 0644); err != nil {
			return "", fmt.Errorf("写入表情包本体失败: %w", err)
		}
	}

	emojiCandidateMu.Lock()
	defer emojiCandidateMu.Unlock()
	list := readEmojiCandidates(d.baseDir)
	for _, item := range list {
		if item.Rel == rel {
			return item.ID, nil
		}
	}
	// 已经在表情包分区里落过的同一实体不再登记候选
	for _, rec := range d.partitionSnapshot(EmojiPartition) {
		if emojiRelFromURL(rec.URL) == rel {
			return "", nil
		}
	}
	candidate := EmojiCandidate{
		ID:        newRecordID(),
		Rel:       rel,
		Source:    strings.TrimSpace(source),
		Timestamp: time.Now().Unix(),
	}
	list = append(list, candidate)
	if err := writeEmojiCandidates(d.baseDir, list); err != nil {
		return "", err
	}
	return candidate.ID, nil
}

// AddChatImageCandidate 全局登记一个聊天图片候选。
func AddChatImageCandidate(srcAbs, source string) (string, error) {
	if globalStore == nil {
		return "", fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.AddEmojiCandidate(srcAbs, source)
}

// removeCandidateLocked 从候选队列移除一条并落盘（调用方持有 emojiCandidateMu）。
func (d *Store) removeCandidateLocked(id string) (EmojiCandidate, bool, error) {
	list := readEmojiCandidates(d.baseDir)
	out := make([]EmojiCandidate, 0, len(list))
	var removed EmojiCandidate
	found := false
	for _, item := range list {
		if item.ID == id {
			removed = item
			found = true
			continue
		}
		out = append(out, item)
	}
	if !found {
		return EmojiCandidate{}, false, nil
	}
	return removed, true, writeEmojiCandidates(d.baseDir, out)
}

// DropEmojiCandidate 丢弃一个候选：删除候选记录与表情包本体。
func (d *Store) DropEmojiCandidate(id string) error {
	emojiCandidateMu.Lock()
	removed, found, err := d.removeCandidateLocked(id)
	emojiCandidateMu.Unlock()
	if err != nil || !found {
		return err
	}
	if removed.Rel != "" && !d.emojiRelReferenced(removed.Rel) {
		abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(removed.Rel))
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			logger.Warn("记忆库", "删除表情包本体失败: %s: %v", removed.Rel, err)
		}
	}
	return nil
}

// emojiRelReferenced 判断表情包本体是否仍被分区记录或候选引用。
func (d *Store) emojiRelReferenced(rel string) bool {
	for _, rec := range d.partitionSnapshot(EmojiPartition) {
		if emojiRelFromURL(rec.URL) == rel {
			return true
		}
	}
	emojiCandidateMu.Lock()
	defer emojiCandidateMu.Unlock()
	for _, item := range readEmojiCandidates(d.baseDir) {
		if item.Rel == rel {
			return true
		}
	}
	return false
}

// EmojiAssetInfo 读取表情包本体的画幅与体积。
func (d *Store) EmojiAssetInfo(rel string) (EmojiAssetInfo, error) {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	info, err := os.Stat(abs)
	if err != nil {
		return EmojiAssetInfo{}, fmt.Errorf("读取表情包本体失败: %w", err)
	}
	width, height, animated, err := probeImageMeta(abs)
	if err != nil {
		return EmojiAssetInfo{}, err
	}
	return EmojiAssetInfo{
		Rel:       rel,
		Animated:  animated,
		Width:     width,
		Height:    height,
		SizeBytes: info.Size(),
	}, nil
}

// EmojiOversized 按静态图 / 多帧图两套标准判断是否超过硬上限。
func EmojiOversized(info EmojiAssetInfo) bool {
	side := info.Width
	if info.Height > side {
		side = info.Height
	}
	hardSide := staticHardSide
	hardBytes := int64(staticHardBytes)
	if info.Animated {
		hardSide = animatedHardSide
		hardBytes = animatedHardBytes
	}
	return side > hardSide || info.SizeBytes > hardBytes
}

// EmojiQuality 画幅与体积的综合质量：警戒值内为满分，硬上限处降为 0。
func EmojiQuality(info EmojiAssetInfo) float32 {
	side := info.Width
	if info.Height > side {
		side = info.Height
	}
	warnSide := float64(staticWarnSide)
	hardSide := float64(staticHardSide)
	warnBytes := float64(staticWarnBytes)
	hardBytes := float64(staticHardBytes)
	if info.Animated {
		warnSide = animatedWarnSide
		hardSide = animatedHardSide
		warnBytes = animatedWarnBytes
		hardBytes = animatedHardBytes
	}
	return float32(math.Min(penalty(float64(side), warnSide, hardSide), penalty(float64(info.SizeBytes), warnBytes, hardBytes)))
}

// penalty 小于警戒值返回 1，达到硬上限返回 0，中间线性衰减。
func penalty(value, warn, hard float64) float64 {
	if hard <= warn {
		return 1
	}
	if value <= warn {
		return 1
	}
	if value >= hard {
		return 0
	}
	return 1 - (value-warn)/(hard-warn)
}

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
				if cosine(vec, rec.Embedding) >= memeHitThreshold {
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

// EvaluateEmojiDescription 为候选描述生成向量，并返回它与抽样记忆的最近邻相似度。
func (d *Store) EvaluateEmojiDescription(ctx context.Context, description string, samples [][]float32) ([]float32, float32, error) {
	text := strings.TrimSpace(description)
	if text == "" {
		return nil, 0, fmt.Errorf("表情包描述为空")
	}
	vector, err := d.embedText(ctx, currentEmbeddingModel(), text)
	if err != nil {
		return nil, 0, fmt.Errorf("生成表情包向量失败: %w", err)
	}
	best := float32(0)
	for _, vec := range samples {
		if len(vec) != len(vector) {
			continue
		}
		if sim := cosine(vec, vector); sim > best {
			best = sim
		}
	}
	return vector, best, nil
}

// AdmitEmojiCandidateVector 用一个已算好的向量把候选写入表情包分区。
func (d *Store) AdmitEmojiCandidateVector(id, description string, vector []float32) error {
	text := strings.TrimSpace(description)
	if text == "" || len(vector) == 0 {
		return fmt.Errorf("表情包入库参数不完整")
	}
	emojiCandidateMu.Lock()
	list := readEmojiCandidates(d.baseDir)
	var found EmojiCandidate
	ok := false
	for _, item := range list {
		if item.ID == id {
			found = item
			ok = true
			break
		}
	}
	emojiCandidateMu.Unlock()
	if !ok {
		return fmt.Errorf("表情包候选不存在: %s", id)
	}
	rec := Record{
		ID:        newRecordID(),
		Content:   text,
		URL:       "/file/read/" + found.Rel,
		Timestamp: nowUnix(),
		Embedding: vector,
	}
	if err := d.appendRecord(EmojiPartition, rec); err != nil {
		return err
	}
	emojiCandidateMu.Lock()
	_, _, err := d.removeCandidateLocked(id)
	emojiCandidateMu.Unlock()
	if err != nil {
		logger.Warn("记忆库", "候选入库后清理队列失败: %v", err)
	}
	logger.Info("记忆库", "表情包入库: %s", found.Rel)
	return nil
}

// EmojiAdmitSimilarity 候选入库所需的最低最近邻相似度。
func EmojiAdmitSimilarity() float32 { return memeAdmitSimilarity }

// probeImageMeta 读取图片画幅与是否为多帧图。
//
// 静态图与多帧图使用同一套探测入口，但调用方在判定与打分时使用不同阈值。
func probeImageMeta(abs string) (int, int, bool, error) {
	f, err := os.Open(abs)
	if err != nil {
		return 0, 0, false, fmt.Errorf("打开图片失败: %w", err)
	}
	defer f.Close()

	head := make([]byte, 12)
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, 0, false, fmt.Errorf("读取图片头失败: %w", err)
	}
	switch {
	case bytes.HasPrefix(head, []byte("GIF8")):
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析 GIF 画幅失败: %w", err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, gifFrameCount(f) > 1, nil
	case bytes.HasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WEBP":
		animated := hasChunk(f, "ANMF")
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, err := webp.DecodeConfig(f)
		if err == nil {
			return cfg.Width, cfg.Height, animated, nil
		}
		// 动图 WebP 的 DecodeConfig 可能失败，退回 VP8X 头直接取画幅
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		w, h, vpErr := vp8xMeta(f)
		if vpErr != nil {
			return 0, 0, false, err
		}
		return w, h, animated, nil
	case bytes.HasPrefix(head, []byte("\x89PNG")):
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析 PNG 画幅失败: %w", err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, hasChunk(f, "acTL"), nil
	default:
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析图片画幅失败: %w", err)
		}
		return cfg.Width, cfg.Height, false, nil
	}
}

// gifFrameCount 统计 GIF 帧数；解析失败按单帧处理。
func gifFrameCount(r io.Reader) int {
	g, err := gif.DecodeAll(r)
	if err != nil || len(g.Image) <= 0 {
		return 1
	}
	return len(g.Image)
}

// hasChunk 判断 RIFF/PNG 数据中是否含指定块（用于识别动图）。
func hasChunk(r io.Reader, name string) bool {
	data, err := io.ReadAll(r)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(name))
}

// vp8xMeta 从 VP8X 块读取动图 WebP 的画幅。
func vp8xMeta(r io.Reader) (int, int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, 0, err
	}
	idx := bytes.Index(data, []byte("VP8X"))
	if idx < 0 || idx+18 > len(data) {
		return 0, 0, fmt.Errorf("无法解析 WebP 画幅")
	}
	// VP8X: 4 字节块名 + 4 字节长度 + 4 字节标志 + 3 字节宽 + 3 字节高（小端，值减一）
	base := idx + 12
	w := int(data[base]) | int(data[base+1])<<8 | int(data[base+2])<<16
	h := int(data[base+3]) | int(data[base+4])<<8 | int(data[base+5])<<16
	return w + 1, h + 1, nil
}
