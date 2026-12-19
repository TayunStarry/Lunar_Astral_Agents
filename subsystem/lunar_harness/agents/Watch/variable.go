package Watch

// variable.go 观影能力的常量与模块名。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// Module 观影能力日志模块名
	Module = "BilibiliWatch"
	// impressionCommentMax 直驱印象采集的评论条数
	impressionCommentMax = 60
	// impressionDanmakuMax 直驱印象采集的弹幕条数
	impressionDanmakuMax = 80
	// modelPrimary 主推理模型角色（工具模型不可用时的回落模型）
	modelPrimary = "primary_reasoning"
)

// 观影工具（Run）的参数。
const (
	// autoWatchAgent 选片智能体的 Agent 标识（即引擎的 cache_key，不得漂移）
	autoWatchAgent = "watch_select"
	// autoWatchRole 选片在推理实况里的角色标签
	autoWatchRole = agentinfo.NameWatchSelect
	// autoWatchTimeout 一次观影的总超时：挑片 + 下载 + 看一段都在这个预算内，
	// 超时返回错误由工具体系回填给模型（回合随之收尾，不会无限挂住）
	autoWatchTimeout = 5 * time.Minute
	// autoWatchCandidates 送进选片的候选条数
	autoWatchCandidates = 20
	// autoWatchAttempts 选片到试播的最大轮数：某条拿不到播放地址就换下一条候选
	autoWatchAttempts = 3
	// selectPromptFile 选片提示词
	selectPromptFile = "watchSelect.md"
	// selectJSONPromptFile 选片 JSON 提示词（先验路由工具文本生成）
	selectJSONPromptFile = "watchSelectJSON.md"
	// selectToolName 选片结果的唯一提交通道
	selectToolName = "submit_watch_choice"
	// selectTimeout 单次选片调用超时
	selectTimeout = 90 * time.Second
	// selectAttempts 选片总尝试次数（含首次）
	selectAttempts = 2
	// watchQuality 播放地址清晰度（360P，抽帧够用且下载快）
	watchQuality = 32
	// watchDownloadTimeout 下载窗口所在视频的超时
	watchDownloadTimeout = 2 * time.Minute
	// maxWatchVideoBytes 单个下载体积上限（抽帧只需要画面，不做收藏入库）
	maxWatchVideoBytes = 256 << 20
)

// selectTool 选片结果的提交约定：只读工具参数，不解析正文。
var selectTool = agentbase.ToolDefinition{
	Type: "function",
	Function: agentbase.ToolFunctionDef{
		Name:        selectToolName,
		Description: "提交选中的视频与想发到群里的一句话（唯一输出通道）。",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"bvid": map[string]any{
					"type":        "string",
					"description": "候选里被选中的 BV 号，必须与候选完全一致",
				},
				"reason": map[string]any{
					"type":        "string",
					"description": "一句第一人称的话，说明为什么想看它、想和大家聊什么",
				},
			},
			"required":             []string{"bvid", "reason"},
			"additionalProperties": false,
		},
	},
}

// videoInfo 视频元信息（用于材料排版）。
type videoInfo struct {
	Title       string
	Owner       string
	Duration    int
	PublishTime int64
	Desc        string
	Aid         int64
	Cid         int64
}
