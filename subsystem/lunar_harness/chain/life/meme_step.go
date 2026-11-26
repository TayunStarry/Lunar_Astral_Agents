package life

// meme_step.go 生活链固定阶段五：表情包候选入库与模因剪裁。
//
// 一轮只做三件事：
//   1) 候选按原图句柄取视觉描述：这张图已经看过时直接命中已有描述，
//      零模型调用；
//   2) 描述向量化后与抽样记忆比对，与既有记忆毫无关联的候选丢弃、不入库；
//   3) 表情包库达到规模后做末尾淘汰，只清理评分断档明显的尾部。
//
// 解读失败属于可重试状态：候选原样留在队列里等下一轮，
// 本轮不重复重发同一张图，避免一次失败被放大成连续多条失败日志。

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

	admitted, dropped := trimEmojiCandidates(ctx, store, candidates, samples)
	removed := trimEmojiLibrary(store, samples)

	if admitted+dropped+removed > 0 {
		logger.Info(Module, "[生活] 模因剪裁：入库 %d 张，丢弃候选 %d 张，末尾淘汰 %d 张（库 %d 张）",
			admitted, dropped, removed, store.EmojiLibrarySize())
	}
	return nil
}

// trimEmojiCandidates 解读候选图片并按判定结果入库或丢弃。
func trimEmojiCandidates(ctx context.Context, store *memory.Store, candidates []memory.EmojiCandidate, samples [][]float32) (admitted, dropped int) {
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return admitted, dropped
		}
		// 本体缺失或超过硬上限：再解读也不会成功，直接清掉候选
		if reason := candidateUnusable(store, candidate); reason != "" {
			if err := store.DropEmojiCandidate(candidate.ID); err != nil {
				logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", err)
			} else {
				dropped++
				logger.Warn(Module, "[生活] 表情包候选不可用（%s），已丢弃: %s", reason, candidate.Rel)
			}
			continue
		}
		// 解读走原图句柄：同内容已经看过时直接命中已有描述，不再调用视觉模型；
		// 原图已被回收时无法解读，候选清掉，避免一条坏记录一直挂在队列里。
		res, ok := resource.Lookup(candidate.Handle)
		if !ok || res.State != resource.StateActive {
			if err := store.DropEmojiCandidate(candidate.ID); err != nil {
				logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", err)
			} else {
				dropped++
				logger.Warn(Module, "[生活] 表情包候选原图已不可用，已丢弃: %s", candidate.Handle)
			}
			continue
		}
		description, err := Vision.DescribeMedia(candidate.Handle, "")
		if err != nil {
			logger.Warn(Module, "[生活] 表情包候选解读失败，保留待下轮: %s: %v", candidate.Handle, err)
			continue
		}
		description = strings.TrimSpace(description)
		if description == "" {
			if err := store.DropEmojiCandidate(candidate.ID); err != nil {
				logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", err)
			} else {
				dropped++
			}
			continue
		}
		err = store.AdmitEmojiCandidate(ctx, candidate.ID, description, samples)
		switch {
		case err == nil:
			admitted++
		case errors.Is(err, memory.ErrEmojiIrrelevant):
			if dropErr := store.DropEmojiCandidate(candidate.ID); dropErr != nil {
				logger.Warn(Module, "[生活] 丢弃表情包候选失败: %v", dropErr)
			} else {
				dropped++
			}
		default:
			// 嵌入不可用等可重试状态：候选保留到下一轮
			logger.Warn(Module, "[生活] 表情包候选入库失败，保留待下轮: %v", err)
		}
	}
	return admitted, dropped
}

// candidateUnusable 返回候选无法解读的原因；空串表示可以继续解读。
func candidateUnusable(store *memory.Store, candidate memory.EmojiCandidate) string {
	if strings.TrimSpace(candidate.Handle) == "" {
		return "缺少原图句柄"
	}
	if strings.TrimSpace(candidate.Rel) == "" {
		return "本体路径为空"
	}
	info, err := store.EmojiAssetInfo(candidate.Rel)
	if err != nil {
		return "本体缺失"
	}
	if memory.EmojiOversized(info) {
		return "超出体积或画幅上限"
	}
	return ""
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
