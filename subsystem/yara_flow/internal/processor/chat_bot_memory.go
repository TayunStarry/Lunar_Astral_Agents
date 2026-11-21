package processor

import (
	"context"
	"fmt"
	"strings"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

func (bot *ChatBot) appendGlobalMemory(processedMsg *platform.ProcessedMessage, decisionResult *types.DecisionResult, replyContextSummary string) string {
	if decisionResult == nil || !decisionResult.SearchMemory {
		return replyContextSummary
	}
	if bot.memModule == nil || processedMsg == nil || strings.TrimSpace(processedMsg.Content) == "" {
		return replyContextSummary
	}

	topK := bot.config.Memory.TopK
	if topK <= 0 {
		topK = 3
	}
	ctx := context.Background()

	// 全局事实：按人聚合、天然跨群，每条带人名。
	facts, err := bot.memModule.Recall(ctx, memory.RecallRequest{
		Query:     processedMsg.Content,
		AllScopes: true,
		Kinds:     []memory.Kind{memory.KindFact},
		TopK:      topK,
	})
	if err != nil {
		logger.Sugar.Warnw("[记忆] 回复阶段事实召回失败", "error", err)
		facts = nil
	}
	// 情景事件：补充机器人自己/本群"做过/说过/推荐过什么"，每条带来源群与时间。
	episodes, err := bot.memModule.Recall(ctx, memory.RecallRequest{
		Query:     processedMsg.Content,
		AllScopes: true,
		Kinds:     []memory.Kind{memory.KindEpisode},
		TopK:      3,
	})
	if err != nil {
		logger.Sugar.Warnw("[记忆] 回复阶段情景召回失败", "error", err)
		episodes = nil
	}

	globalText, _ := bot.memModule.RenderLines(ctx, facts)
	epText, _ := bot.memModule.RenderLines(ctx, episodes)

	if globalText == "" && epText == "" {
		return replyContextSummary
	}

	var merged string
	switch {
	case globalText != "" && epText != "":
		merged = globalText + "\n\n【我经历过的相关事件】\n" + epText
	case epText != "":
		merged = "【我经历过的相关事件】\n" + epText
	default:
		merged = globalText
	}

	logger.Sugar.Infow("全局记忆检索成功", "source", "memory")
	metrics.RecordMemoryQuery(false, topK)

	if replyContextSummary != "" {
		return replyContextSummary + "\n\n" + merged
	}
	return merged
}

// buildProfileContext 查询本轮回复对象的人物画像，生成带姓名的自然语言上下文。
// 画像来自 internal/memory（mem_profiles 投影；无投影时由 live 事实拼装）。
func (bot *ChatBot) buildProfileContext(userID, displayName string) string {
	if userID == "" || bot.memModule == nil {
		return ""
	}
	text, err := bot.memModule.ProfileCard(context.Background(), userID, bot.config.Memory.TopK)
	if err != nil {
		logger.Sugar.Warnw("[记忆] 画像读取失败", "error", err)
		return ""
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = userID
	}
	return fmt.Sprintf("【人物画像】以下是「%s」的人物信息：\n%s", name, text)
}

// buildJargonContext 合并 Planner 的 unknown_words 和自动消息扫描，去重后生成黑话解释。
func (bot *ChatBot) buildJargonContext(decision *types.DecisionResult, content string) string {
	if bot.jargonManager == nil || content == "" {
		return ""
	}

	seen := make(map[string]bool)
	var explanations []string

	// 1. Planner 标记的 unknown_words（优先）
	if decision != nil && len(decision.UnknownWords) > 0 {
		for _, word := range decision.UnknownWords {
			word = strings.TrimSpace(word)
			if word == "" || seen[word] {
				continue
			}
			entry, err := bot.jargonManager.Lookup(word)
			if err != nil || entry == nil {
				continue
			}
			seen[word] = true
			explanations = append(explanations, fmt.Sprintf("%s意思是%s", word, entry.Meaning))
		}
	}

	// 2. 自动扫描消息内容中的已知黑话（去重）
	entries := bot.jargonManager.ScanMessage(content)
	for _, e := range entries {
		if seen[e.Word] {
			continue
		}
		seen[e.Word] = true
		explanations = append(explanations, fmt.Sprintf("%s意思是%s", e.Word, e.Meaning))
	}

	if len(explanations) == 0 {
		return ""
	}
	return "群里用的词：" + strings.Join(explanations, "；")
}

// ingestStoredMessage 把已落库的会话消息交给 memory.Ingest。
// 这是写路径唯一入口：群聊入站、私聊入站、出站消息都从这里入队，
// 抽取、规则闸、嵌入、画像投影全部在 internal/memory 内完成。
func (bot *ChatBot) ingestStoredMessage(msgRowID int64, groupID, senderID string) {
	if bot == nil || bot.memModule == nil || msgRowID <= 0 {
		return
	}
	scope := memory.ScopeFor(groupID, senderID)
	if scope.String() == "" {
		return
	}
	if err := bot.memModule.Ingest(context.Background(), []memory.Message{{ID: msgRowID, Scope: scope}}); err != nil {
		logger.Sugar.Warnw("[记忆] 消息入队失败", "msg_row_id", msgRowID, "error", err)
	}
}
