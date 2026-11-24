package life

import (
	"context"
	"math/rand"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/DiaryWriter"
	"LunarSubsystem/LunarHarness/agents/LifeChooser"
	"LunarSubsystem/LunarHarness/agents/LifeSpeaker"
	"LunarSubsystem/LunarHarness/agents/MemoryCondenser"
	"LunarSubsystem/LunarHarness/agents/MemoryConsolidator"
	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/chain/viewer"
	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

const (
	// Module 生活体系日志模块名
	Module = "Life"
	// stateFile 生活状态文件（相对 LocalDir）
	stateFile = "database/life/life_state.json"
	// defaultIdleThreshold 默认生活冷却：600 个空闲 Tick（10 分钟）
	defaultIdleThreshold = 600
	// wishWindow 未来愿望摘要窗口
	wishWindow = time.Hour
	// memoryClusterThreshold 相似条目聚类阈值
	memoryClusterThreshold float32 = 0.90
	// memoryGroupMaxItems 单个合并组的条目上限，避免模型输入过大
	memoryGroupMaxItems = 8
	// forumPostCooldown 自主发帖冷却：回复不限次，发新话题至少隔这么久，避免每轮都刷帖
	forumPostCooldown = 6 * time.Hour
	// diaryWindow 日记的 24 小时窗口：距离上次写完不足该时长时不触发、不消耗额度。
	diaryWindow = 24 * time.Hour
	// diaryDigestMaxLookback 日记汇总的记忆时间范围。
	diaryDigestMaxLookback = diaryWindow
	// activityTextLimit 状态字段文案上限（按句读截断，避免长记录把状态撑爆）
	activityTextLimit = 80
	// activityReasonLimit 失败 / 早退原因在状态字段里的长度上限
	activityReasonLimit = 40
	// dazeChance 每轮进入生活事件判定时的发呆概率（百分比）。
	dazeChance = 50
)

// 默认事件额度：单位为「次/自然日」，跨日清零。
//
// 权重随机机制已移除，事件类型只由「生活选择」智能体在仍有额度的事件里挑选：
//
//	| 事件     | 每日额度 | 依据                                                      |
//	|----------|----------|-----------------------------------------------------------|
//	| watch    | 12 次    | 正式分支；有已下载片段才有意义，占用最高的资源               |
//	| forum    | 6 次     | 模型驱动休闲；发帖另有冷却                                  |
//	| creative | 32 次    | 低频高价值；超过额度后自然退出可选列表                       |
//	| diary    | 1 次     | 每天最多一篇；另有 24 小时窗口，写完后当天不会再次触发         |
//	| speak    | 6 次     | 随口说一句，可推前端或发给随机白名单群友/群聊                |
//
// daze 不是可选事件：它由每轮固定 50% 概率或额度耗尽时直接触发，不消耗额度。
// 记忆整理与更新心情等仍是每轮固定步骤，不占额度。storyboard 只接受强制事件。
var defaultQuotas = map[string]int{
	"watch":    12,
	"forum":    6,
	"creative": 32,
	"diary":    1,
	"speak":    6,
	// 以下事件不作为日常可选类型，只接受工具/命令强制触发。
	"daze":       0,
	"storyboard": 0,
}

// eventParams 单个事件的每日额度。
type eventParams struct {
	Quota int
}

func paramsOf(id string) eventParams {
	if quota, ok := defaultQuotas[id]; ok {
		return eventParams{Quota: quota}
	}
	return eventParams{Quota: 1}
}

var (
	mu       sync.Mutex
	state    = State{Version: 1, Used: map[string]int{}}
	registry []Event

	// wishDueHook 到期愿望入队（由 lunar 注入，返回入队条数）
	wishDueHook func() int
	// wishUpcomingHook 未来窗口内愿望摘要（由 lunar 注入）
	wishUpcomingHook func(time.Time, time.Duration) string
	// dialogueRoundsHook 各角色最近若干轮的成对交互（由 lunar 注入）
	dialogueRoundsHook func() []wishchain.Round
	// idleThreshold 可通过配置覆盖（当前先用默认值）
	idleThreshold = defaultIdleThreshold

	// 以下为外部依赖注入点：生产环境直接落到引擎/智能体，测试替换为确定性桩，
	// 避免单元测试依赖全局记忆库实例、真实嵌入服务与模型服务。

	// mergeHook 相似组的模型整合：返回合并正文，或「整组没有可整理正文」的舍弃决定。
	mergeHook = func(ctx context.Context, contents []string) (MemoryConsolidator.Result, error) {
		return MemoryConsolidator.Consolidate(ctx, MemoryConsolidator.Request{Contents: contents})
	}
	// randHook 生活链随机源（50% 发呆判定）；生产用 math/rand.Intn，测试可替换。
	randHook = rand.Intn
	// chooseLifeEventHook 生活选择智能体：在仍有额度的事件类型里挑一个。
	chooseLifeEventHook = func(ctx context.Context, req ChoiceRequest) (string, error) {
		candidates := make([]LifeChooser.Candidate, 0, len(req.Candidates))
		for _, candidate := range req.Candidates {
			candidates = append(candidates, LifeChooser.Candidate{
				ID: candidate.ID, Label: candidate.Label, Remaining: candidate.Remaining,
			})
		}
		return LifeChooser.Choose(ctx, LifeChooser.Request{
			Now: req.Now, Mood: req.Mood, Records: req.Records, Candidates: candidates,
		})
	}
	// speakHook 生活发言智能体：按人设、刚刚做过的事与当前时间构造一句发言。
	speakHook = func(ctx context.Context, req SpeakRequest) (SpeakResult, error) {
		result, err := LifeSpeaker.Speak(ctx, LifeSpeaker.Request{
			Now: req.Now, Mood: req.Mood, Records: req.Records,
		})
		if err != nil {
			return SpeakResult{}, err
		}
		return SpeakResult{Text: result.Text, Channel: result.Channel}, nil
	}
	// pushUtteranceHook 以月华名义推送文本到前端并写入近期记忆；由装配层注入。
	pushUtteranceHook = func(text string) {
		logger.Warn(Module, "[生活] 前端推送钩子未注入，这句发言没有送到前端")
	}
	// recordUtteranceHook 只写入近期记忆、不推送前端；由装配层注入。
	recordUtteranceHook = func(text string) {
		logger.Warn(Module, "[生活] 近期记忆写入钩子未注入，这句发言没有进入近期记忆")
	}
	// whitelistTargetHook 从白名单群友/群聊里随机挑一个投递目标。
	whitelistTargetHook = func() (WhitelistTarget, bool) {
		target, ok := DialogueBridging.RandomWhitelistTarget()
		if !ok {
			return WhitelistTarget{}, false
		}
		return WhitelistTarget{Kind: target.Kind, ID: target.ID, Name: target.Name}, true
	}
	// bridgeSendHook 调度通讯桥接智能体执行一次投递。
	bridgeSendHook = func(instruction string) (string, error) {
		return DialogueBridging.Run(instruction)
	}

	// 以下为每轮固定步骤的注入点，测试可替换为记录调用顺序的桩。
	// 顺序在 steps.go 的 runFixedSteps 中显式书写，不依赖任何表遍历。

	// wishStepHook 固定步骤一：结算愿望并联动心情。
	wishStepHook = settleWishesStep
	// moodStepHook 固定步骤二：更新心情。
	moodStepHook = updateMoodStep
	// affectionStepHook 固定步骤三：更新对他人态度。
	affectionStepHook = updateAffectionStep
	// memoryPendingStepHook 固定步骤四：合并记忆待处理条目。
	memoryPendingStepHook = mergePendingMemories
	// memoryMergeRunHook 固定步骤四的实际整理执行器；测试可替换以统计调用次数。
	memoryMergeRunHook = runMemoryBatches
	// memeTrimStepHook 固定步骤五：表情包候选入库与模因剪裁。
	memeTrimStepHook = memeTrimStep

	// 以下为回合第 2~4 步「机会性维护」的注入点。
	// 三步按固定顺序执行，任一步失败或条件不满足都只记录、不中断后续步骤。

	// ensureWatchlistHook 第 2 步：待看列表为空时补齐候选、审核、入库与切片下载。
	ensureWatchlistHook func(context.Context) (viewer.WatchlistResult, error) = viewer.EnsureWatchlist
	// biliAutoRespondHook 第 3 步：回应 B 站 @ 与自己的视频/动态评论区。
	biliAutoRespondHook func(context.Context) (viewer.AutoRespondResult, error) = viewer.AutoRespondOnBilibili
	// forumAutoRespondHook 第 4 步：回应互助论坛的未读消息。
	forumAutoRespondHook func(context.Context) (MutualForum.Summary, error) = MutualForum.AutoRespondUnread
	// pauseHook 协作式让出判定：复用观影链的 SetPauseHook / ErrPaused 机制，不引入抢占式中断。
	pauseHook func() bool = viewer.PauseRequested

	// watchStepHook 看视频分支：生活事件分支与工具触发共用同一实现。
	watchStepHook func(context.Context, string) (viewer.WatchOutcome, error) = viewer.WatchNextSegment
	// diaryWriteHook 日记分支：把最近 24 小时的记忆整理成一篇日记正文。
	diaryWriteHook = func(ctx context.Context, material string) (string, error) {
		return DiaryWriter.Write(ctx, DiaryWriter.Request{Material: material})
	}
	// condenseHook 整理产物超过单条上限时的自动精简实现。
	condenseHook = func(ctx context.Context, text string, limit int) (string, error) {
		return MemoryCondenser.Condense(ctx, MemoryCondenser.Request{Text: text, Limit: limit})
	}
	// setActivityHook 按事件类型写入「我刚刚在干的事情」状态字段。
	setActivityHook func(kind, text string) = activity.Set
)
