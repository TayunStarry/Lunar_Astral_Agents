package Vision

// watch.go 动图 / 视频的观看
//
// 视频按 60 秒切片，动图整体一片；每一片以「原始 URL + 起止时间 + 句柄」交给引擎，
// 抽帧尺寸/数量/帧率由原生媒体层自动定档。本文件只负责模型调用与结果收敛。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// mediaURLFor 返回资源给引擎读取的原始地址。
func mediaURLFor(res resource.Resource) string {
	if url := strings.TrimSpace(res.URL); url != "" {
		return url
	}
	return resource.FileReadURL(res.BlobPath)
}

// videoPart 构造一个交给引擎自动抽帧的视频片段。
// 只给原始 URL、句柄与起止时间，帧数 / 帧率 / 尺寸全部由原生媒体层定档。
func videoPart(res resource.Resource, start, end float64) agentbase.ContentPart {
	return agentbase.ContentPart{
		Type: "video",
		Video: &agentbase.VideoURL{
			URL:    mediaURLFor(res),
			Handle: res.Handle,
			Start:  start,
			End:    end,
		},
	}
}

// watchSlices 观看切片序列，返回整体感受（无定向问题时写回资源目录）
func watchSlices(res resource.Resource, slices []multimodal.WatchSlice, label, question string) (string, error) {
	if len(slices) == 0 {
		return "", fmt.Errorf("未从 %s 中抽取到可用画面", res.Handle)
	}
	system := agentbase.PromptText("lifeRole.md")
	if strings.TrimSpace(question) != "" {
		return watchQuestion(system, res, question)
	}

	parts := make([]string, 0, len(slices))
	for index, slice := range slices {
		text, err := watchSlice(system, res, label, slice, index+1, len(slices))
		if err != nil {
			logger.Warn("CrystalAstral", "视觉理解：%s 第 %d/%d 片观看失败: %v", res.Handle, index+1, len(slices), err)
			continue
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("未能生成 %s 的观看感受", res.Handle)
	}

	result := parts[0]
	if len(parts) > 1 {
		if merged, mergeErr := mergeImpressions(system, len(slices), strings.Join(parts, "\n\n")); mergeErr == nil {
			result = merged
		} else {
			logger.Warn("CrystalAstral", "视觉理解：%s 整体感受合成失败，退回逐片拼接: %v", res.Handle, mergeErr)
			result = strings.Join(parts, "\n\n")
		}
	}
	storeResourceSummary(res, result)
	return result, nil
}

// watchSlice 观看一个切片（失败自动重试一次）
func watchSlice(system string, res resource.Resource, label string, slice multimodal.WatchSlice, index, total int) (string, error) {
	task := WatchTask(index, total, slice, "这是"+label+"画面。")
	parts := []agentbase.ContentPart{
		{Type: "text", Text: task},
		// 视频顺带把这一片的声音听一遍：抽音轨 → 人声分离 → ASR → 强制对齐，
		// 转写文本与画面一起作为本片的观看材料（见 video_audio.go）。
		{Type: "text", Text: sliceSpeech(res, slice.Start, slice.End)},
		videoPart(res, slice.Start, slice.End),
	}
	parts = dropEmptyTextParts(parts)
	messages := []agentbase.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: parts},
	}
	return agentbase.ChatWithRetryOptions(roleLabel, messages, nil, fmt.Sprintf("%s 第 %d/%d 片", label, index, total),
		// 视觉理解是看画面取事实，显式关闭思考。
		agentbase.ChatOptions{Extra: agentbase.NoThinkingExtra()})
}

// dropEmptyTextParts 丢掉内容为空的文本片段（例如没抽到语音的切片），
// 避免把空字符串当成一处材料塞给模型。
func dropEmptyTextParts(parts []agentbase.ContentPart) []agentbase.ContentPart {
	out := make([]agentbase.ContentPart, 0, len(parts))
	for _, part := range parts {
		if part.Type == "text" && strings.TrimSpace(part.Text) == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

// watchQuestion 针对整段影像的定向提问：整段视频交给引擎自动抽帧后单次回答
func watchQuestion(system string, res resource.Resource, question string) (string, error) {
	parts := []agentbase.ContentPart{
		{Type: "text", Text: WatchQuestionTask(question)},
		videoPart(res, 0, 0),
	}
	messages := []agentbase.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: parts},
	}
	return agentbase.ChatWithRetryOptions(roleLabel, messages, nil, "影像定向提问",
		// 视觉理解是看画面取事实，显式关闭思考。
		agentbase.ChatOptions{Extra: agentbase.NoThinkingExtra()})
}

// mergeImpressions 把多片观看感受合成为一段整体感受
func mergeImpressions(system string, total int, concatenated string) (string, error) {
	task := fmt.Sprintf("%s\n\n以上是同一段影像按时间顺序的 %d 段观看记录：\n%s",
		WatchMergeTask(), total, concatenated)
	merged, err := agentbase.ChatWithRetryOptions(roleLabel, []agentbase.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: task},
	}, nil, "整体感受",
		// 视觉理解是看画面取事实，显式关闭思考。
		agentbase.ChatOptions{Extra: agentbase.NoThinkingExtra()})
	if err != nil {
		return "", err
	}
	merged = strings.TrimSpace(merged)
	if merged == "" {
		return "", fmt.Errorf("整体感受为空")
	}
	return merged, nil
}
