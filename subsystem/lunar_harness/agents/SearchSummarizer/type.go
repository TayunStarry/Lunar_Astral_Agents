package SearchSummarizer

// type.go 搜索摘要智能体的全部类型定义。

// Source 一份参与摘要的页面正文（搜索结果页或详情页）。
type Source struct {
	Label string // 来源标签（如「搜索结果页」「详情页 1」）
	Title string // 页面标题
	URL   string // 页面地址
	Text  string // 页面正文（已由抓取层按动态配额提取）
}

// Strategy 长内容处理策略。
type Strategy string

const (
	// StrategySingle 内容未超过单次调用预算：一次总结。
	StrategySingle Strategy = "single"
	// StrategySegment 分段提取摘要后对所有分段摘要做二次整合。
	StrategySegment Strategy = "segment"
	// StrategyTruncate 在标点位置截断超长内容后再做总结。
	StrategyTruncate Strategy = "truncate"
)

// Capacity 一次摘要链路的动态容量规划。
//
// 全部字段均由摘要模型的实际上下文窗口（token）减去真实提示词骨架开销、输出预留与
// 安全余量推导；模型上下文窗口变化时自动伸缩，不存在写死的字符上限。
type Capacity struct {
	Model               string // 实际使用的模型名（default_reasoning）
	ContextTokens       int    // 模型上下文窗口（token）
	SingleInputTokens   int    // 单次总结（单次/截断策略）可容纳的正文 token 预算
	SingleOutputTokens  int    // 单次总结的最终输出 token 预留
	ChunkInputTokens    int    // 分段策略中每段正文可容纳的 token 预算
	SegmentOutputTokens int    // 每段摘要的输出 token 预留
	FinalInputTokens    int    // 二次整合可容纳的全部分段摘要 token 预算
	FinalOutputTokens   int    // 二次整合最终摘要的输出 token 预留
	MaxSegments         int    // 二次整合最多容纳的分段数
	ExtractTotalRunes   int    // 抓取阶段可提取的总字符配额（按每字 1 token 保守换算）
}

// ContentPlan 针对具体内容生成的策略规划结果。
type ContentPlan struct {
	Strategy       Strategy
	TotalTokens    int
	SourceCount    int
	HeadingCount   int
	ParagraphCount int
	ChunkCount     int
}

// chatMessage 聊天消息（OpenAI 兼容形态）。
type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}
