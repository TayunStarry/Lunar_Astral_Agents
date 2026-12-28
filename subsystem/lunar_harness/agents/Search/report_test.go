package Search

// report_test.go 输出收口测试：摘要优先、否定占位与失败时走动态预算兜底。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/executors/WebCrawler"
)

func TestComposeReportUsesValidDigest(t *testing.T) {
	out := composeReport(reportInput{
		Query:  "测试查询",
		Digest: "这是模型生成的最终摘要。",
	})
	if out != "这是模型生成的最终摘要。" {
		t.Fatalf("有效摘要应直接返回，实际 %q", out)
	}
}

func TestComposeReportReplacesNoRelevanceWithFallback(t *testing.T) {
	in := reportInput{
		Query:      "测试查询",
		EngineName: "必应",
		Digest:     "未检索到与问题直接相关的信息。",
		Fallback:   "【页面一】\n页面正文介绍了模型参数与训练数据。",
		Pages: []WebCrawler.PageCapture{{
			Title:     "页面一",
			Domain:    "example.com",
			TextChars: 18,
		}},
		Elapsed: "1.2s",
	}
	out := composeReport(in)
	if strings.Contains(out, "未检索到与问题直接相关的信息") {
		t.Fatalf("不应输出否定占位句: %q", out)
	}
	if !strings.Contains(out, "页面正文介绍了模型参数与训练数据") {
		t.Fatalf("兜底应包含动态预算正文摘录: %q", out)
	}
	if !strings.Contains(out, "测试查询") || !strings.Contains(out, "页面一") {
		t.Fatalf("兜底应包含检索词与来源信息: %q", out)
	}
}
