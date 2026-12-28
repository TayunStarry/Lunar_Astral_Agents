package SearchSummarizer

// variable.go 搜索摘要智能体的常量与共享依赖。
//
// 摘要链路只调度 default_reasoning（主多模态模型）：单次总结、分段总结、二次整合
// 全部复用同一智能体标识与同一模型，既统一了执行流程，也便于引擎复用系统提示词前缀。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 智能体标识与数据导出 ID。
	// 分段摘要与最终整合共用同一标识，保持上下文前缀可复用。
	AgentID = "search_summarizer"
	// modelRole 推理实况与工具目录使用的显示名。
	modelRole = agentinfo.NameSearchSummarizer

	// 任务型提示词文件（系统段与用户模板由 ---user--- 分隔）。
	promptSingle  = "searchSummarySingle.md"
	promptSegment = "searchSummarySegment.md"
	promptMerge   = "searchSummaryMerge.md"
	// promptUserMarker 提示词中「系统段 / 用户模板」的分隔标记。
	promptUserMarker = "\n---user---\n"

	// loopRetries 模型输出陷入循环等可恢复异常时的额外重试次数。
	loopRetries = 1
	// modelTimeout 单次摘要模型调用超时。
	modelTimeout = 180 * time.Second

	// 以下常量均为「相对模型上下文窗口的比例」，不是固定字数/字符阈值。
	// 所有输入输出预算统一由 PlanCapacity 按 default_reasoning 的实际上下文窗口推导。
	safetyMarginRatio    = 0.06 // 上下文安全余量，吸收 token 估算误差
	segmentOutputRatio   = 0.12 // 单段摘要输出预留
	finalOutputRatio     = 0.22 // 最终摘要输出预留
	minSegmentShareRatio = 0.07 // 每段摘要至少占用的上下文比例，用于推导最大分段数
	// segmentPreferRatio 内容超出单次预算达到该倍数时优先分段（截断损失过大）。
	segmentPreferRatio = 1.35
	// structuredHeadingMin / structuredParaMin 判定「结构清晰长文」的门槛（特征数量，不是字数）。
	structuredHeadingMin = 3
	structuredParaMin    = 3
)

// summaryModel 摘要链路统一调度的模型（config.AgentMultimodalModel 即 default_reasoning）。
var summaryModel = config.AgentMultimodalModel
