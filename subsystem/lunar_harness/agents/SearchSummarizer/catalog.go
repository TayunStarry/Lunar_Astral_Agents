package SearchSummarizer

// catalog.go 搜索摘要智能体的工具目录（供工具列表与数据导出展示）。

import "LunarSubsystem/LunarHarness/protocol/agentinfo"

// ToolCatalog 返回搜索摘要智能体的能力清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:   AgentID,
		Name: modelRole,
		Note: "搜索摘要：统一调度 default_reasoning，按模型实际上下文窗口动态规划内容预算；短内容一次总结，长内容自动选择「分段摘要+二次整合」或「标点截断后总结」。",
		Tools: []agentinfo.Tool{
			{Name: "digest_search_results", Description: "根据原始问题与检索词，对抓取到的页面正文生成最终摘要（自动适配长内容策略）"},
		},
	}}
}
