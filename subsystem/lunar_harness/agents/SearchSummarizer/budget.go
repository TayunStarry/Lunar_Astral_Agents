package SearchSummarizer

// budget.go 动态上下文容量规划与 token 估算。
//
// 硬性约定：内容处理上限一律由 default_reasoning 的实际上下文窗口动态推导，
// 不保留任何固定字符/字数阈值；不同上下文窗口的模型各自吃满预算且不越界。

import (
	"fmt"
	"math"
	"unicode"

	"LunarSubsystem/SelenodeRuntime/runtime"
)

// tokenUnitsPerToken 以四分之一 token 为最小计量单位，整数累加避免浮点误差。
const tokenUnitsPerToken = 4

// runeTokenUnits 估算单个字符占用的「四分之一 token」数。
// 中文/假名/谚文按 1 字≈1 token 保守计；ASCII 字母数字按 4 字符≈1 token；
// 其余字符（标点、空白、符号、emoji 等）按 2 字符≈1 token。
func runeTokenUnits(r rune) int {
	switch {
	case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
		return tokenUnitsPerToken
	case r < 128:
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return 1
		}
		return 2
	default:
		return tokenUnitsPerToken
	}
}

// estimateTokenUnits 估算文本占用的四分之一 token 单位数（可精确累加）。
func estimateTokenUnits(text string) int {
	units := 0
	for _, r := range text {
		units += runeTokenUnits(r)
	}
	return units
}

// estimateTokens 估算文本的 token 数（向上取整，整体偏保守）。
func estimateTokens(text string) int {
	if text == "" {
		return 0
	}
	return (estimateTokenUnits(text) + tokenUnitsPerToken - 1) / tokenUnitsPerToken
}

// ratioTokens 按上下文窗口比例向上取整（至少 1 token）。
func ratioTokens(contextTokens int, ratio float64) int {
	tokens := int(math.Ceil(float64(contextTokens) * ratio))
	if tokens < 1 {
		return 1
	}
	return tokens
}

// tokensToRunes 把 token 预算换算为提示词中的保守字数上限（按每字 1 token）。
func tokensToRunes(tokens int) int {
	if tokens < 1 {
		return 1
	}
	return tokens
}

// PlanCapacity 按摘要模型的实际上下文窗口规划本次摘要链路容量。
//
// instruction 是原始问题，query 是检索词；二者长度会计入提示词固定开销。
// 返回值所有字段均由 default_reasoning 的上下文窗口、三段真实提示词骨架与调用
// 文本长度推导：模型上下文窗口越大，可处理的正文配额越大。
func PlanCapacity(instruction, query string) (Capacity, error) {
	model, ok := runtime.ModelKey(summaryModel)
	if !ok {
		return Capacity{}, fmt.Errorf("无法解析摘要模型 %s 的配置", summaryModel)
	}
	if model.Ctx <= 0 {
		return Capacity{}, fmt.Errorf("摘要模型 %s 的上下文窗口无效（%d token）", summaryModel, model.Ctx)
	}
	ctxTokens := model.Ctx

	singleSys, singleTpl, err := loadPromptPair(promptSingle)
	if err != nil {
		return Capacity{}, fmt.Errorf("读取单次摘要提示词失败: %w", err)
	}
	segmentSys, segmentTpl, err := loadPromptPair(promptSegment)
	if err != nil {
		return Capacity{}, fmt.Errorf("读取分段摘要提示词失败: %w", err)
	}
	mergeSys, mergeTpl, err := loadPromptPair(promptMerge)
	if err != nil {
		return Capacity{}, fmt.Errorf("读取整合摘要提示词失败: %w", err)
	}
	if singleSys == "" || singleTpl == "" || segmentSys == "" || segmentTpl == "" || mergeSys == "" || mergeTpl == "" {
		return Capacity{}, fmt.Errorf("摘要提示词内容为空（系统段与用户模板均不能为空）")
	}

	safety := ratioTokens(ctxTokens, safetyMarginRatio)
	usable := ctxTokens - safety
	if usable <= 0 {
		return Capacity{}, fmt.Errorf("摘要模型 %s 的上下文窗口过小（%d token）", summaryModel, ctxTokens)
	}

	finalOutput := ratioTokens(ctxTokens, finalOutputRatio)
	segmentOutput := ratioTokens(ctxTokens, segmentOutputRatio)
	outputHint := fmt.Sprint(tokensToRunes(finalOutput))

	// 固定开销按真实模板渲染空内容估算：系统段 + 模板固定文案 + 指令 + 检索词 + 篇幅提示。
	singleOverhead := estimateTokens(singleSys) + estimateTokens(renderPrompt(singleTpl,
		"{instruction}", instruction,
		"{query}", query,
		"{output_limit}", outputHint,
		"{longtext}", ""))
	segmentOverhead := estimateTokens(segmentSys) + estimateTokens(renderPrompt(segmentTpl,
		"{instruction}", instruction,
		"{query}", query,
		"{segment_index}", "1",
		"{segment_total}", "2",
		"{output_limit}", fmt.Sprint(tokensToRunes(segmentOutput)),
		"{segment_text}", ""))
	mergeOverhead := estimateTokens(mergeSys) + estimateTokens(renderPrompt(mergeTpl,
		"{instruction}", instruction,
		"{query}", query,
		"{output_limit}", outputHint,
		"{summaries}", ""))

	singleInput := usable - singleOverhead - finalOutput
	finalInput := usable - mergeOverhead - finalOutput

	// 最终整合输入需要容纳每一段的摘要标题与正文；据此反推最大分段数与单段输出上限。
	mergeItemOverhead := estimateTokens("### 第 99/99 段摘要\n\n")
	minSegment := ratioTokens(ctxTokens, minSegmentShareRatio)
	maxSegments := finalInput / (minSegment + mergeItemOverhead)
	if maxSegments < 1 {
		maxSegments = 1
	}
	segmentCapByMerge := finalInput/maxSegments - mergeItemOverhead
	if segmentCapByMerge < segmentOutput {
		segmentOutput = segmentCapByMerge
	}
	chunkInput := usable - segmentOverhead - segmentOutput

	if singleInput <= 0 || finalInput <= 0 || segmentOutput <= 0 || chunkInput <= 0 {
		return Capacity{}, fmt.Errorf("摘要模型 %s 的上下文窗口过小（%d token），无法容纳摘要提示词与输出", summaryModel, ctxTokens)
	}

	return Capacity{
		Model:               summaryModel,
		ContextTokens:       ctxTokens,
		SingleInputTokens:   singleInput,
		SingleOutputTokens:  finalOutput,
		ChunkInputTokens:    chunkInput,
		SegmentOutputTokens: segmentOutput,
		FinalInputTokens:    finalInput,
		FinalOutputTokens:   finalOutput,
		MaxSegments:         maxSegments,
		ExtractTotalRunes:   tokensToRunes(chunkInput * maxSegments),
	}, nil
}
