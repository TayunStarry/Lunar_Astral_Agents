package SearchSummarizer

// report.go 摘要结果的兜底与校验：否定占位句识别、上下文预算内的正文抽取兜底。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/internal/textutil"
)

// normalizeSources 清理来源字段并丢弃空正文来源。
func normalizeSources(sources []Source) []Source {
	out := make([]Source, 0, len(sources))
	for _, source := range sources {
		source.Label = strings.TrimSpace(source.Label)
		source.Title = strings.TrimSpace(source.Title)
		source.URL = strings.TrimSpace(source.URL)
		source.Text = strings.TrimSpace(source.Text)
		if source.Text == "" {
			continue
		}
		out = append(out, source)
	}
	return out
}

// isNoRelevanceDigest 判断模型输出是否为「未检索到」式否定占位句。
func isNoRelevanceDigest(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	if len([]rune(lower)) > 40 {
		return false
	}
	phrases := []string{
		"未检索到", "没有检索到", "未找到与", "没有找到与", "没有找到相关",
		"未找到相关", "无法回答", "没有相关信息", "未发现相关", "无法提供相关",
	}
	for _, phrase := range phrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// IsNoRelevance 供链路层判断摘要是否退化为否定占位句。
func IsNoRelevance(text string) bool {
	return isNoRelevanceDigest(text)
}

// ExtractiveDigest 按动态上下文预算生成确定性正文抽取兜底。
//
// 摘要模型调用失败或输出否定占位句时，由调用方用本函数替代；预算同样来自
// default_reasoning 的实际上下文窗口，不依赖固定字数上限。
func ExtractiveDigest(sources []Source) (string, error) {
	cleaned := normalizeSources(sources)
	if len(cleaned) == 0 {
		return "", fmt.Errorf("无可抽取的页面正文")
	}
	capacity, err := PlanCapacity("", "")
	if err != nil {
		return "", err
	}
	return extractiveDigest(cleaned, capacity), nil
}

// extractiveDigest 在单次输入预算内按来源平均分配 token 配额，截取每页正文摘要。
func extractiveDigest(sources []Source, capacity Capacity) string {
	if len(sources) == 0 || capacity.SingleInputTokens <= 0 {
		return "页面正文为空，未获取到可摘要的内容。"
	}
	perSource := capacity.SingleInputTokens / len(sources)
	if perSource < 1 {
		perSource = 1
	}
	var b strings.Builder
	for _, source := range sources {
		body := strings.TrimSpace(source.Text)
		if body == "" {
			continue
		}
		title := textutil.FirstNonEmpty(source.Title, source.URL, source.Label)
		header := fmt.Sprintf("【%s】\n", title)
		remaining := perSource - estimateTokens(header)
		if remaining <= 0 {
			continue
		}
		excerpt := truncateAtPunctuation(body, remaining)
		if excerpts := strings.TrimSpace(excerpt); excerpts == "" {
			continue
		} else {
			excerpt = excerpts
		}
		b.WriteString(header)
		b.WriteString(excerpt)
		b.WriteString("\n\n")
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "页面正文为空，未获取到可摘要的内容。"
	}
	return out
}
