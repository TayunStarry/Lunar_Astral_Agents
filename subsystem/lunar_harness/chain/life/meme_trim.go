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
	"errors"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Vision"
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
			// 本体已经不在本地：下一轮再解读也不会成功，直接丢弃候选并删除这条记忆，
			// 不让一条坏记录一直挂在队列里反复重试。
			if errors.Is(err, resource.ErrSourceNotFound) {
				if dropErr := store.DropEmojiCandidate(candidate.ID); dropErr != nil {
					logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", dropErr)
				} else {
					dropped++
					logger.Warn(Module, "[生活] 表情包本体不存在，已删除候选: %s", candidate.Rel)
				}
				continue
			}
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
//
// Source 用「相对 LocalDir 的路径」交给 Admit，由它自行拼 LocalDir 并做穿越校验；
// 这里若先拼一次再传进去，LocalDir 是相对路径（默认 local_data）时会被拼成
// local_data/local_data/...，本体明明存在也会被判成「本地来源不存在」。
func describeMemeCandidate(rel string) (string, error) {
	result, err := resource.Admit(resource.AdmitInput{
		SourceKind: resource.SourceKindPath,
		Source:     rel,
		Origin:     resource.OriginEngineTemp,
		KindHint:   resource.KindImage,
	})
	if err != nil {
		return "", err
	}
	// 1) 候选自身已有描述：直接用，不再调用视觉模型。
	if text := resource.ParseTextOfResource(result.Handle); text != "" {
		return text, nil
	}
	// 2) 同内容的其他副本已经看过：把描述抄回候选，避免重复调用与「没收到描述」。
	if text := resource.ParsedTextByHash(result.Kind, result.ContentHash); text != "" {
		if res, err := resource.Resolve(result.Handle); err == nil {
			_ = resource.SetSummary(res.ID, text, nil)
		}
		return text, nil
	}
	text, err := Vision.DescribeMedia(result.Handle, "")
	if err != nil {
		return "", err
	}
	// 3) 描述成功但写回失败时，下一轮仍会重复调用；这里再补一次写回。
	if resource.ParseTextOfResource(result.Handle) == "" {
		if res, err := resource.Resolve(result.Handle); err == nil {
			_ = resource.SetSummary(res.ID, text, nil)
		}
	}
	return text, nil
}
