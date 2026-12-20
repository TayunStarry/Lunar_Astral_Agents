package memory

// meme.go 表情包候选队列：登记、丢弃与入库。
//
// 候选只承载操作性状态（本体路径 + 原始资源句柄 + 来源），
// 真正的语义判定（向量相似度、是否入库）在 AdmitEmojiCandidate 完成。
// 本文件不调用视觉模型：解读由生活链把候选句柄交给视觉智能体完成。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/vecmath"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// emojiCandidateMu 候选队列文件的串行保护（文件很小，读写都走这一次锁）。
var emojiCandidateMu sync.Mutex

// emojiRelFromURL 把前端地址还原成相对 LocalDir 的路径。
func emojiRelFromURL(rawURL string) string {
	const prefix = "/file/read/"
	rel := strings.TrimPrefix(strings.TrimSpace(rawURL), prefix)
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
// 图片本体复制到表情包目录（内容寻址命名），并记下原图句柄：
// 解读时直接读原图已有的描述，不需要再看一次图。
func (d *Store) AddEmojiCandidate(srcAbs, handle, source string) (string, error) {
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
		Handle:    strings.TrimSpace(handle),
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
func AddChatImageCandidate(srcAbs, handle, source string) (string, error) {
	if globalStore == nil {
		return "", fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.AddEmojiCandidate(srcAbs, handle, source)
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

// AdmitEmojiCandidate 把候选向量化并判定入库。
//
// 先验路由工具可用时直接对表情包本体做视觉嵌入（与文本嵌入同一向量空间），
// 不再经过「独立视觉模型转写描述 + 独立嵌入模型生成向量」的两步流程；
// 工具不可用或图片读取失败时才退回描述文本嵌入。
//
// 与既有记忆毫无近邻时返回 ErrEmojiIrrelevant，由调用方丢弃候选；
// 其余错误（嵌入不可用等）属于可重试状态，候选保留到下一轮。
func (d *Store) AdmitEmojiCandidate(ctx context.Context, id, description string, samples [][]float32) error {
	text := strings.TrimSpace(description)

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
	if text == "" && found.Rel == "" {
		return fmt.Errorf("表情包描述为空")
	}

	vector, err := d.emojiVector(ctx, found, text)
	if err != nil {
		return fmt.Errorf("生成表情包向量失败: %w", err)
	}
	if len(samples) > 0 {
		best := float32(0)
		for _, sample := range samples {
			if len(sample) != len(vector) {
				continue
			}
			if sim := float32(vecmath.Cosine(sample, vector)); sim > best {
				best = sim
			}
		}
		if best < memeAdmitSimilarity {
			return ErrEmojiIrrelevant
		}
	}

	content := text
	if content == "" {
		content = filepath.Base(found.Rel)
	}
	rec := Record{
		ID:        newRecordID(),
		Content:   content,
		URL:       "/file/read/" + found.Rel,
		Timestamp: nowUnix(),
		Embedding: vector,
	}
	if _, err := d.appendRecord(EmojiPartition, rec); err != nil {
		return err
	}
	emojiCandidateMu.Lock()
	_, _, err = d.removeCandidateLocked(id)
	emojiCandidateMu.Unlock()
	if err != nil {
		logger.Warn("记忆库", "候选入库后清理队列失败: %v", err)
	}
	logger.Info("记忆库", "表情包入库: %s", found.Rel)
	return nil
}

// emojiVector 优先用先验路由工具对表情包本体做视觉嵌入；不可用时退回描述文本嵌入。
func (d *Store) emojiVector(ctx context.Context, cand EmojiCandidate, description string) ([]float32, error) {
	if agentbase.NativePriorInvokeEnabled() && strings.TrimSpace(cand.Rel) != "" {
		abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(cand.Rel))
		if raw, err := os.ReadFile(abs); err == nil && len(raw) > 0 {
			vec, embedErr := agentbase.PriorEmbedImage(ctx, raw, imageMimeByExt(filepath.Ext(abs)))
			if embedErr == nil && len(vec) > 0 {
				return vec, nil
			}
			if embedErr != nil {
				logger.Warn("记忆库", "表情包视觉嵌入失败，回落描述文本嵌入: %v", embedErr)
			}
		}
	}
	if strings.TrimSpace(description) == "" {
		return nil, fmt.Errorf("表情包描述为空")
	}
	return d.embedText(ctx, description)
}

func imageMimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/png"
	}
}
