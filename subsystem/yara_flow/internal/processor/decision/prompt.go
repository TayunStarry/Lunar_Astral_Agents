package decision

import (
	"fmt"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

func (dm *DecisionMaker) buildDecisionSystem(processedMsg *platform.ProcessedMessage, contextSummary string, emotionalContext string) string {
	senderName := processedMsg.OriginalMessage.SenderName
	if senderName == "" {
		senderName = processedMsg.OriginalMessage.SenderID
	}

	systemData := config.BuildDecisionSystemBase(
		processedMsg.OriginalMessage.GroupID != "",
		senderName,
		processedMsg.OriginalMessage.GroupName,
	)

	systemContent := config.RenderDecisionSystem(systemData)

	now := time.Now()
	timeContext := fmt.Sprintf("当前日期时间：%s (%s)\n%s",
		now.Format("2006-01-02 15:04:05"),
		chineseWeekday(now.Weekday()),
		timeOfDayContext(now))

	// 当前情绪作为独立字段注入，避免混进历史摘要，语义更清楚
	out := timeContext
	if emotionalContext != "" {
		out = out + "\n\n" + emotionalContext
	}
	// 对话历史摘要注入 system prompt（长期记忆）
	if contextSummary != "" {
		out = out + "\n\n[对话历史摘要]\n" + contextSummary
	}
	return out + "\n\n" + systemContent
}

func chineseWeekday(d time.Weekday) string {
	switch d {
	case time.Sunday:
		return "星期日"
	case time.Monday:
		return "星期一"
	case time.Tuesday:
		return "星期二"
	case time.Wednesday:
		return "星期三"
	case time.Thursday:
		return "星期四"
	case time.Friday:
		return "星期五"
	case time.Saturday:
		return "星期六"
	default:
		return d.String()
	}
}

func (dm *DecisionMaker) buildFallbackDecision(err error) *types.DecisionResult {
	return &types.DecisionResult{
		Thought:     fmt.Sprintf("（LLM调用失败降级: %v）", err),
		Actions:     []string{"reply"},
		ThinkLevel:  0,
		ReplyNeeded: true,
	}
}
