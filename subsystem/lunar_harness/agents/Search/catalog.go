package Search

// catalog.go 联网检索链路的工具目录（供工具列表与数据导出展示）。

import "LunarSubsystem/LunarHarness/protocol/agentinfo"

// ToolCatalog 返回联网检索链路的能力清单。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID:   "web_search",
		Name: "网络搜索",
		Kind: agentinfo.KindChain,
		Note: "联网检索：确定性查询规划 → 按模型上下文窗口动态规划容量 → 原生浏览器多引擎降级抓取 → default_reasoning 统一摘要（短内容单次、长内容自动分段整合或标点截断）。",
		Tools: []agentinfo.Tool{
			{Name: "web_search", Description: "联网搜索并总结页面内容"},
			{Name: "read_url", Description: "读取指定页面并生成摘要"},
		},
	}}
}
