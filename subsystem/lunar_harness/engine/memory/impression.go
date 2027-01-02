package memory

// impression.go 用户印象缓存：用真实记忆向量调用反向理解，聚合出“之前聊过啥”的粗略印象。
//
// 定位说明：这里是记忆向量派生出的短期展示缓存，不是第二套跨轮语义记忆存储；
// 完整内容仍以记忆库为准，细节由人格通过记忆检索自行核对。
// 印象落盘保存一段时间，并在该用户分区发生记忆整理/内容管理更新时失效并重新生成。

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

const (
	// impressionsFileName 用户印象缓存文件名（由 engine/database 归入 database/json）。
	impressionsFileName = "user_impressions.json"
	// impressionsFileVersion 缓存文件结构版本；版本不符直接重建。
	impressionsFileVersion = 1
	// impressionSampleRecent / impressionSampleRandom：每次生成时采样的最近条目与随机条目上限。
	// 这是反向理解的选材规模，不是对记忆正文的截断。
	impressionSampleRecent = 4
	impressionSampleRandom = 4
	// impressionConceptThreshold 概念头置信度门槛；低于该值说明概念是模型兜底输出，不用于聚合。
	impressionConceptThreshold = 0.35
	// impressionMaxConcepts / impressionMaxRefs：聚合印象的输出条数上限（选材，不截断单条原文）。
	impressionMaxConcepts = 8
	impressionMaxRefs     = 2
	// impressionTTL 印象缓存有效期；到期后由对话侧触发后台刷新。
	impressionTTL = 7 * 24 * time.Hour
	// impressionRetryInterval 同一用户异步刷新失败后的最小重试间隔。
	impressionRetryInterval = 60 * time.Second
)

type impressionFileState struct {
	Version int                       `json:"version"`
	Users   map[string]UserImpression `json:"users"`
}

// loadImpressionsLocked 载入用户印象缓存（调用方持有 d.mu 写锁）。
func (d *Store) loadImpressionsLocked() {
	d.impressions = make(map[string]UserImpression)
	raw, err := os.ReadFile(database.PathFor(d.localDir, impressionsFileName))
	if err != nil {
		return
	}
	var state impressionFileState
	if err := json.Unmarshal(raw, &state); err != nil || state.Version != impressionsFileVersion {
		logger.Warn("FileManager", "[记忆] 用户印象缓存损坏或版本不符，将重新生成: %v", err)
		return
	}
	if state.Users != nil {
		d.impressions = state.Users
	}
}

// saveImpressionsLocked 原子落盘用户印象缓存（调用方持有 d.mu 写锁）。
func (d *Store) saveImpressionsLocked() error {
	return writeJSONFile(database.PathFor(d.localDir, impressionsFileName), impressionFileState{
		Version: impressionsFileVersion,
		Users:   d.impressions,
	})
}

// invalidateImpressionLocked 让某位用户的印象失效（调用方持有 d.mu 写锁）。
// 记忆整理/内容管理更新该用户分区后调用；下一次刷新会基于新记忆重新生成。
func (d *Store) invalidateImpressionLocked(user string) {
	if d.impressions == nil {
		return
	}
	if _, ok := d.impressions[user]; !ok {
		return
	}
	delete(d.impressions, user)
	if err := d.saveImpressionsLocked(); err != nil {
		logger.Warn("FileManager", "[记忆] 用户印象失效落盘失败 %s: %v", user, err)
	}
}

// UserImpression 读取某位用户仍在有效期内的印象缓存。
func (d *Store) UserImpression(user string) (UserImpression, bool) {
	user = strings.TrimSpace(user)
	if user == "" {
		return UserImpression{}, false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.initialized {
		return UserImpression{}, false
	}
	imp, ok := d.impressions[user]
	if !ok || strings.TrimSpace(imp.Impression) == "" {
		return UserImpression{}, false
	}
	if imp.GeneratedAt > 0 && time.Since(time.Unix(imp.GeneratedAt, 0)) > impressionTTL {
		return UserImpression{}, false
	}
	return imp, true
}

// RequestUserImpressionRefresh 异步触发某位用户的印象刷新（单飞去重，失败有冷却）。
func (d *Store) RequestUserImpressionRefresh(user string) {
	user = strings.TrimSpace(user)
	if user == "" || !d.Ready() {
		return
	}
	d.impressionMu.Lock()
	if d.impressionInflight[user] {
		d.impressionMu.Unlock()
		return
	}
	now := time.Now()
	if last := d.impressionLastTry[user]; last > 0 && now.Sub(time.Unix(last, 0)) < impressionRetryInterval {
		d.impressionMu.Unlock()
		return
	}
	d.impressionInflight[user] = true
	d.impressionLastTry[user] = now.Unix()
	d.impressionMu.Unlock()

	go func() {
		defer func() {
			d.impressionMu.Lock()
			delete(d.impressionInflight, user)
			d.impressionMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := d.RefreshUserImpression(ctx, user); err != nil {
			logger.Warn("FileManager", "[记忆] 用户印象后台刷新失败 %s: %v", user, err)
		}
	}()
}

// RefreshUserImpression 重新生成某位用户的印象并落盘。
func (d *Store) RefreshUserImpression(ctx context.Context, user string) error {
	return d.RefreshUserImpressions(ctx, []string{user})
}

// RefreshUserImpressions 批量刷新用户印象（记忆整理完成后按受影响分区调用）。
func (d *Store) RefreshUserImpressions(ctx context.Context, users []string) error {
	if !d.Ready() {
		return nil
	}
	seen := make(map[string]bool, len(users))
	var firstErr error
	for _, raw := range users {
		user := strings.TrimSpace(raw)
		if user == "" || seen[user] {
			continue
		}
		seen[user] = true
		if err := d.refreshUserImpression(ctx, user); err != nil {
			logger.Warn("FileManager", "[记忆] 用户印象刷新失败 %s: %v", user, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (d *Store) refreshUserImpression(ctx context.Context, user string) error {
	d.impressionMu.Lock()
	defer d.impressionMu.Unlock()

	records := d.userImpressionCandidates(user)
	if len(records) == 0 {
		d.mu.Lock()
		d.invalidateImpressionLocked(user)
		d.mu.Unlock()
		return nil
	}
	selected, vectors := selectImpressionSamples(records, impressionSampleRecent, impressionSampleRandom)
	if len(vectors) == 0 {
		return nil
	}
	result, err := agentbase.PriorReverse(ctx, vectors)
	if err != nil {
		return err
	}
	impression := composeUserImpression(result.Results, selected)
	if strings.TrimSpace(impression) == "" {
		return nil
	}
	var latest int64
	for _, rec := range records {
		if rec.Timestamp > latest {
			latest = rec.Timestamp
		}
	}
	d.mu.Lock()
	d.impressions[user] = UserImpression{
		Impression:    impression,
		GeneratedAt:   time.Now().Unix(),
		MemoryCount:   len(records),
		LastTimestamp: latest,
		SampleCount:   len(selected),
	}
	err = d.saveImpressionsLocked()
	d.mu.Unlock()
	return err
}

// userImpressionCandidates 取该用户分区中可用的用户发言向量（不含助手与空记录）。
func (d *Store) userImpressionCandidates(user string) []Record {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.initialized {
		return nil
	}
	records := d.records[user]
	out := make([]Record, 0, len(records))
	for _, rec := range records {
		if rec.Role != RoleUser {
			continue
		}
		if strings.TrimSpace(rec.Content) == "" || len(rec.Embedding) == 0 {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// selectImpressionSamples 采样：最近一部分 + 随机一部分，均按条目选择，不改写正文。
func selectImpressionSamples(records []Record, recentN, randomN int) ([]Record, [][]float32) {
	ordered := append([]Record(nil), records...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Timestamp != ordered[j].Timestamp {
			return ordered[i].Timestamp < ordered[j].Timestamp
		}
		return ordered[i].ID < ordered[j].ID
	})
	n := len(ordered)
	if n == 0 {
		return nil, nil
	}
	recentStart := n - recentN
	if recentStart < 0 {
		recentStart = 0
	}
	selected := make([]Record, 0, recentN+randomN)
	selected = append(selected, ordered[recentStart:]...)
	remaining := ordered[:recentStart]
	if randomN > 0 && len(remaining) > 0 {
		perm := rand.Perm(len(remaining))
		take := randomN
		if take > len(remaining) {
			take = len(remaining)
		}
		for i := 0; i < take; i++ {
			selected = append(selected, remaining[perm[i]])
		}
	}
	kept := make([]Record, 0, len(selected))
	vectors := make([][]float32, 0, len(selected))
	for _, rec := range selected {
		if len(rec.Embedding) == 0 {
			continue
		}
		kept = append(kept, rec)
		vectors = append(vectors, rec.Embedding)
	}
	return kept, vectors
}

// composeUserImpression 聚合反向理解结果：
//   - 概念置信度达标时，用高频概念概括“之前聊过什么”；
//   - 置信度不足时（概念头处于兜底输出），改用该条记忆的参考文本作为“提到过”的素材；
//   - 只做选材与拼接，不截断任何单条原文。
func composeUserImpression(results []agentbase.PriorReverseItem, records []Record) string {
	conceptCount := make(map[string]int)
	var conceptOrder []string
	var refs []string
	refSeen := make(map[string]bool)
	for i, item := range results {
		if item.TopConceptProb >= impressionConceptThreshold && len(item.Concepts) > 0 {
			for _, raw := range item.Concepts {
				concept := strings.TrimSpace(raw)
				if concept == "" {
					continue
				}
				if _, ok := conceptCount[concept]; !ok {
					conceptOrder = append(conceptOrder, concept)
				}
				conceptCount[concept]++
			}
			continue
		}
		ref := strings.TrimSpace(item.MemoryRef)
		if ref == "" && i < len(records) {
			ref = strings.TrimSpace(records[i].Content)
		}
		if ref == "" || refSeen[ref] {
			continue
		}
		refSeen[ref] = true
		refs = append(refs, ref)
	}
	sort.SliceStable(conceptOrder, func(i, j int) bool {
		return conceptCount[conceptOrder[i]] > conceptCount[conceptOrder[j]]
	})
	if len(conceptOrder) > impressionMaxConcepts {
		conceptOrder = conceptOrder[:impressionMaxConcepts]
	}
	// 参考文本优先保留较短的原始发言，避免单条长记录挤占印象。
	sort.SliceStable(refs, func(i, j int) bool {
		return len([]rune(refs[i])) < len([]rune(refs[j]))
	})
	if len(refs) > impressionMaxRefs {
		refs = refs[:impressionMaxRefs]
	}
	parts := make([]string, 0, 2)
	if len(conceptOrder) > 0 {
		parts = append(parts, "之前聊过："+strings.Join(conceptOrder, "、"))
	}
	if len(refs) > 0 {
		parts = append(parts, "提到过："+strings.Join(refs, "；"))
	}
	return strings.Join(parts, "；")
}
