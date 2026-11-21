package forum

// forum.go 论坛链：互助论坛的单轮调度与状态推进。
//
// 分层职责：
//   - 本链保留：整体超时、运行时标题、记忆库读写（写入与召回）；
//   - 跨轮上下文全部来自记忆库「月华·论坛」分组，不再持有包级消息历史；
//   - 写路径串行化不在此层：发帖/回复/轮次/申领统一由 agents/MutualForum 的唯一写锁保证；
//   - 模型调用、工具声明与实现、实况上报留在 agents/MutualForum（RunRound）；
//   - 本链不内嵌任何模型调用。

import (
	"context"
	"errors"
	"strings"

	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

var (
	// runRound 单轮模型调用入口；测试可替换为桩函数以隔离模型与论坛服务。
	runRound = MutualForum.RunRound
	// loadMemoryContext 从记忆库召回论坛经历；测试可替换。
	loadMemoryContext = defaultLoadMemoryContext
	// recordMemory 写入本轮论坛记忆；测试可替换。
	recordMemory = defaultRecordMemory
)

// Ready 返回互助论坛是否就绪（桥接层健康检查）。
func Ready() bool {
	return MutualForum.Ready()
}

// Run 接收对话者的自然语言需求：召回记忆 → 执行一轮模型调用 → 写回记忆。
func Run(instruction string) (RunResult, error) {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return RunResult{}, errors.New("请用自然语言说明要在论坛里做什么")
	}

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()

	memoryText := loadMemoryContext(ctx, instruction)
	text, err := runRound(ctx, instruction, memoryText)
	if err != nil {
		return RunResult{}, err
	}
	activityText := MutualForum.LastActionActivity()
	if activityText == "" {
		activityText = activity.WatchTitle("互助论坛")
	}
	result := RunResult{Text: text, Activity: activityText}
	if err := recordMemory(ctx, forumRoundRecord(instruction, text)); err != nil {
		logger.Warn("MutualForum", "写入论坛记忆失败: %v", err)
	}
	return result, nil
}
