package life

// meme_trim.go 生活链固定阶段五：模因剪裁。
//
// 记忆流程（合并待处理条目）结束后执行：
//   1) 处理表情包候选：视觉解读 → 向量化 → 判定是否入库；
//   2) 从记忆库随机抽样 1000 条向量，对表情包库打分（命中率 / 画幅 / 体积）；
//   3) 末尾淘汰：只清理评分断档极低的尾部，且单次不超过整库 30%；
//      表情包库规模不足时跳过清理，只完成新增入库。
//
// 多帧图与静态图使用不同的画幅 / 体积标准，不互相套用。

import (
	"context"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// memeTrimStep 固定阶段：候选入库 + 模因剪裁。
func memeTrimStep(ctx context.Context) error {
	if !memory.Ready() {
		return nil
	}
	store := memory.Current()
	if store == nil {
		return nil
	}

	candidates := store.ListEmojiCandidates()
	needSamples := len(candidates) > 0 || store.EmojiLibrarySize() >= memory.MemeTrimMinLibrary
	var samples [][]float32
	if needSamples {
		samples = store.SampleChatEmbeddings(memory.MemeTrimSampleSize)
	}

	admitted, dropped := trimEmojiCandidates(ctx, store, samples)
	removed := trimEmojiLibrary(store, samples)

	if admitted+dropped+removed > 0 {
		logger.Info(Module, "[生活] 模因剪裁：入库 %d 张，丢弃候选 %d 张，末尾淘汰 %d 张（库 %d 张）",
			admitted, dropped, removed, store.EmojiLibrarySize())
	}
	return nil
}

// trimEmojiCandidates 解读候选图片并按判定结果入库或丢弃。
func trimEmojiCandidates(ctx context.Context, store *memory.Store, samples [][]float32) (admitted, dropped int) {
	for _, candidate := range store.ListEmojiCandidates() {
		if err := ctx.Err(); err != nil {
			return admitted, dropped
		}
		info, err := store.EmojiAssetInfo(candidate.Rel)
		if err != nil || memory.EmojiOversized(info) {
			// 本体缺失或超过硬上限：直接丢弃，不再进入判定
			if err := store.DropEmojiCandidate(candidate.ID); err != nil {
				logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", err)
			} else {
				dropped++
			}
			continue
		}
		description, err := describeMemeCandidate(candidate.Rel)
		if err != nil {
			// 视觉解读失败属于可重试状态：候选保留到下一轮
			logger.Warn(Module, "[生活] 表情包候选解读失败，保留待下轮: %v", err)
			continue
		}
		description = strings.TrimSpace(description)
		if description == "" {
			_ = store.DropEmojiCandidate(candidate.ID)
			dropped++
			continue
		}
		vector, best, err := store.EvaluateEmojiDescription(ctx, description, samples)
		if err != nil {
			logger.Warn(Module, "[生活] 表情包候选向量化失败，保留待下轮: %v", err)
			continue
		}
		// 与既有记忆毫不相关（无任何近邻）视为无价值，不入库
		if len(samples) > 0 && best < memory.EmojiAdmitSimilarity() {
			_ = store.DropEmojiCandidate(candidate.ID)
			dropped++
			continue
		}
		if err := store.AdmitEmojiCandidateVector(candidate.ID, description, vector); err != nil {
			logger.Warn(Module, "[生活] 表情包候选入库失败: %v", err)
			continue
		}
		admitted++
	}
	return admitted, dropped
}

// trimEmojiLibrary 打分并执行末尾淘汰；规模不足时直接跳过。
func trimEmojiLibrary(store *memory.Store, samples [][]float32) int {
	if store.EmojiLibrarySize() < memory.MemeTrimMinLibrary {
		return 0
	}
	plan := memory.PlanMemeTrim(store.ScoreEmojiLibrary(samples))
	if len(plan.Removals) == 0 {
		return 0
	}
	removed, err := store.ApplyMemeTrim(plan.Removals)
	if err != nil {
		logger.Warn(Module, "[生活] 表情包末尾淘汰失败: %v", err)
		return 0
	}
	return removed
}

// describeMemeCandidate 为候选本体生成视觉描述（优先复用资源目录里的既有描述）。
func describeMemeCandidate(rel string) (string, error) {
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	result, err := resource.Admit(resource.AdmitInput{
		SourceKind: resource.SourceKindPath,
		Source:     abs,
		Origin:     resource.OriginEngineTemp,
		KindHint:   resource.KindImage,
	})
	if err != nil {
		return "", err
	}
	return Vision.DescribeMedia(result.Handle, "")
}
