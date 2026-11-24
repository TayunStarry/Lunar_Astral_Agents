package Musician

// generate.go 演奏者的音乐模型生成阶段：显存互斥切换 → 多候选 AMT token 生成。
//
// 模型调度由统一推理引擎的 scheduler 负责；本文件只负责候选生成与体检挑选。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/music"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/modellease"
)

// generateBestTokens 生成若干候选并选出体检最优者。
func generateBestTokens(brief music.Brief) ([]int, music.Review, error) {
	// 全局切换租约：整个音乐生成窗口内阻塞其他模型调用，避免主模型与音乐模型反复换入换出。
	release := modellease.AcquireSwap()
	defer release()

	description := music.BriefDescription(brief)
	baseSeed := time.Now().UnixNano() % 1_000_000_000
	var best []int
	var bestReview music.Review
	bestScore := math.Inf(1)

	for attempt := 0; attempt < candidateCount; attempt++ {
		descriptionAttempt := description
		temperature, topP := candidateTemperature, candidateTopP
		if attempt > 0 {
			// 带诊断重写：把上一轮体检问题翻译成英文约束，追加在描述后面
			if hint := music.Diagnosis(bestReview); hint != "" {
				descriptionAttempt = description + " " + hint
			}
			temperature, topP = retryTemperature, retryTopP
		}
		ctx, cancel := context.WithTimeout(context.Background(), generationTimeout())
		start := time.Now()
		ids, err := completeMIDITokens(ctx, descriptionAttempt, temperature, topP, baseSeed+int64(attempt*7919))
		cancel()
		if err != nil {
			logger.Warn(module, "["+roleLabel+"] 候选 %d 生成失败: %v", attempt+1, err)
			continue
		}
		review := music.ReviewTokens(ids, brief)
		logger.Info(module, "["+roleLabel+"] 候选 %d 体检: %s（%.1f 秒）", attempt+1, review.String(), time.Since(start).Seconds())
		if review.Score < bestScore {
			best, bestReview, bestScore = ids, review, review.Score
		}
		if len(review.Issues) == 0 {
			break
		}
	}
	if len(best) == 0 {
		return nil, music.Review{}, fmt.Errorf("音乐模型未产出可用旋律")
	}
	return best, bestReview, nil
}

// completeMIDITokens 用统一引擎的 token 级补全生成一段 AMT token 流。
func completeMIDITokens(ctx context.Context, description string, temperature, topP float64, seed int64) ([]int, error) {
	req, err := json.Marshal(map[string]any{
		"prompt":      music.ComposePrompt(description),
		"max_tokens":  musicTokenBudget,
		"temperature": temperature,
		"top_p":       topP,
		"top_k":       0,
		"seed":        seed,
	})
	if err != nil {
		return nil, fmt.Errorf("序列化补全请求失败: %w", err)
	}
	raw, err := agentbase.TokenCompletion(ctx, config.MusicGenerationModel, string(req))
	if err != nil {
		return nil, err
	}
	var out struct {
		Tokens []int `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析补全结果失败: %w", err)
	}
	ids := music.AMTTokenIDs(out.Tokens)
	if len(ids) == 0 {
		return nil, fmt.Errorf("补全未返回 MIDI token")
	}
	return ids, nil
}

// generationTimeout 单次候选生成超时。
func generationTimeout() time.Duration {
	if config.MusicGenerationTimeout > 0 {
		return config.MusicGenerationTimeout
	}
	return 3 * time.Minute
}
