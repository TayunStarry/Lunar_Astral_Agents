package Vision

// variable.go 视觉理解智能体的常量与工具名（业务逻辑不得写在本文件）

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// agentID 智能体标识：KV 快照的 cache_key、计量桶与工具目录共用这一个 ID，
	// 显示名只进实况屏，不进缓存与统计。
	agentID = "vision"
	// roleLabel TUI 实况屏显示的角色标签
	roleLabel = agentinfo.NameVision
	// mediaWatchRolePrompt 观影与影像观看的角色提示词
	mediaWatchRolePrompt = "mediaWatchRole.md"
	// visualFactRulesPrompt 图片描述与影像观看共用的判定标准（唯一来源）
	visualFactRulesPrompt = "visualFactRules.md"
	// minWatchSegmentSeconds 片段观看的最短时长（秒）：更短的视频没有观看价值
	minWatchSegmentSeconds = 1.0
)

// 视觉理解工具名
const (
	// ToolDescribe 观看图片 / 动图并生成或返回内容描述
	ToolDescribe = "vision_describe"
	// ToolAsk 对图片 / 动图提出定向问题
	ToolAsk = "vision_ask"
	// ToolWatch 解读本机视频地址
	ToolWatch = "vision_watch_video"
)
