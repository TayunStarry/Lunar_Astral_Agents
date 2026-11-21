package processor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/outbound"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/decision"
)

// profileInjectionMaxProfiles 每轮注入画像的人数上限。
const profileInjectionMaxProfiles = 3

// profileInjectionMaxChars 单个画像注入的最大字符数。
const profileInjectionMaxChars = 900

// privateEchoChecker 每 60 秒刷新一次私聊事实，出口按 4-gram 覆盖率做影子检查。
// 只读 mem_facts 的 local:/private: 作用域，不收紧召回。
func privateEchoChecker(m *memory.Memory) func(groupID, text string) (string, bool) {
	if m == nil {
		return nil
	}
	var mu sync.Mutex
	var facts []string
	var at time.Time
	return func(groupID, text string) (string, bool) {
		if strings.TrimSpace(groupID) == "" || len([]rune(text)) < 20 {
			return "", false
		}
		mu.Lock()
		if time.Since(at) > time.Minute {
			if got, err := m.PrivateFactTexts(context.Background(), 200); err == nil {
				facts, at = got, time.Now()
			}
		}
		snapshot := facts
		mu.Unlock()
		return outbound.EchoOverlap(text, snapshot)
	}
}

// MemoryContext 统一记忆上下文，供 Planner 和 Replyer 共用。
// 在决策阶段一次构建，避免 Planner 和 Replyer 各自独立检索导致不一致。
type MemoryContext struct {
	// ProfileContext 人物画像描述（预留；当前画像也由 BuildInjection 统一输出）。
	ProfileContext string
	// LightMemory 本群经历（预留给按群时间线；当前由 BuildInjection 统一输出）。
	LightMemory string
	// MemoryFacts 记忆注入块（internal/memory.BuildInjection 的输出）。
	// 为空表示本轮不注入，调用方据此完全不产生 token。
	MemoryFacts string
}

// SetMemoryModule 注入新记忆模块。nil 表示未装配，决策阶段不产生任何注入。
func (bot *ChatBot) SetMemoryModule(m *memory.Memory) {
	bot.memModule = m
	// 出口的私密复述检查：只读本地/私聊作用域的事实，影子模式由出口统一控制。
	outbound.SetEchoChecker(privateEchoChecker(m))
	if bot.builtinRegistry != nil {
		bot.builtinRegistry.SetMemoryModule(m)
	}
	// 出站消息落库后统一交给 memory.Ingest，写路径只保留这一个入口。
	if m != nil {
		chat.SetMessageStoredHook(func(msgRowID int64, groupID, senderID string) {
			bot.ingestStoredMessage(msgRowID, groupID, senderID)
		})
	}
}

// SetToolEmbedder 注入工具语义检索的向量能力（main 在 embedder 就绪后调用）。
// 未注入时 tool_search 退化为关键词匹配，不影响决策主流程。
func (bot *ChatBot) SetToolEmbedder(e decision.ToolEmbedder) {
	if bot.decisionMaker != nil {
		bot.decisionMaker.SetEmbedder(e)
	}
}

// buildMemoryContext 构建统一的记忆上下文。
// 这是决策阶段唯一的记忆装配入口：被动注入的触发、召回归并、预算与去重
// 全部由 internal/memory.BuildInjection 决策，processor 不再自行拼装召回结果。
func (bot *ChatBot) buildMemoryContext(message *platform.Message,
	processedMsg *platform.ProcessedMessage) *MemoryContext {
	mc := &MemoryContext{}
	if bot == nil || bot.config == nil || !bot.config.Memory.Enabled {
		return mc
	}
	if bot.memModule == nil {
		logger.Sugar.Debugw("[记忆] 模块未装配，本轮不注入")
		return mc
	}

	// 画像候选：发送者、被@的人、被回复的人，最多 3 个。
	mc.ProfileContext = bot.buildProfileInjection(message, processedMsg)

	query := ""
	if processedMsg != nil {
		query = processedMsg.Content
	}
	sessionID := message.GroupID
	if sessionID == "" {
		sessionID = message.SenderID
	}

	req := memory.InjectionRequest{
		SessionID: sessionID,
		Query:     query,
		Scope:     memory.ScopeFor(message.GroupID, message.SenderID),
		PersonID:  message.SenderID,
	}
	injection, err := bot.memModule.BuildInjection(context.Background(), req)
	if err != nil {
		logger.Sugar.Warnw("[记忆] 注入构建失败", "error", err)
	}
	blocks := make([]string, 0, 2)
	if injection.Text != "" {
		blocks = append(blocks, injection.Text)
		logger.Sugar.Infow("[记忆] 注入记忆块",
			"items", len(injection.ItemIDs), "chars", len([]rune(injection.Text)))
		// 调试时把真正送给模型的那段原样打出来，便于对照召回质量。
		logger.Sugar.Debugw("[记忆] 注入记忆块原文", "text", injection.Text)
	} else {
		logger.Sugar.Debugw("[记忆] 本轮不注入",
			"skipped", injection.Skipped, "reason", injection.SkipReason)
	}
	// 启发式印象召回：默认关闭，开启后按窗口/间隔/新增消息节流。
	if heuristic, herr := bot.memModule.BuildHeuristicInjection(context.Background(), req); herr == nil && heuristic.Text != "" {
		blocks = append(blocks, heuristic.Text)
		logger.Sugar.Infow("[记忆] 注入启发式记忆块", "chars", len([]rune(heuristic.Text)))
	}
	if len(blocks) == 0 {
		return mc
	}
	mc.MemoryFacts = strings.Join(blocks, "\n\n")
	return mc
}

// buildProfileInjection 给 Planner 构建本轮人物画像块。
// 候选顺序：当前发送者 → 被@的人 → 被回复的人，最多 3 人。
func (bot *ChatBot) buildProfileInjection(message *platform.Message,
	processedMsg *platform.ProcessedMessage) string {
	if bot.memModule == nil || message == nil {
		return ""
	}
	botID := ""
	if bot.config != nil {
		botID = strings.TrimSpace(bot.config.Bot.QQ)
	}
	ids := make([]string, 0, profileInjectionMaxProfiles)
	seen := make(map[string]bool, profileInjectionMaxProfiles)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || id == "all" || id == botID || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	add(message.SenderID)
	if processedMsg != nil {
		for _, id := range processedMsg.MentionedUsers {
			add(id)
		}
		add(processedMsg.ReplySenderID)
	}
	if len(ids) == 0 {
		return ""
	}
	if len(ids) > profileInjectionMaxProfiles {
		ids = ids[:profileInjectionMaxProfiles]
	}

	ctx := context.Background()
	names, err := bot.memModule.DisplayNames(ctx, ids)
	if err != nil {
		logger.Sugar.Debugw("[记忆] 画像昵称解析失败，退回原始 id", "error", err)
	}
	blocks := make([]string, 0, len(ids))
	for _, id := range ids {
		text, err := bot.memModule.ProfileCard(ctx, id, bot.config.Memory.TopK)
		if err != nil || strings.TrimSpace(text) == "" {
			continue
		}
		name := strings.TrimSpace(names[id])
		if name == "" {
			name = id
		}
		blocks = append(blocks, fmt.Sprintf("%s：\n  %s",
			name, truncateProfileText(text, profileInjectionMaxChars)))
	}
	if len(blocks) == 0 {
		return ""
	}
	text := "【人物画像-内部参考】\n" +
		"以下内容仅供内部推理，不要向用户逐字复述。\n" +
		"与当前对话冲突时，以当前对话为准。\n\n" +
		strings.Join(blocks, "\n\n")
	logger.Sugar.Debugw("[记忆] 注入人物画像原文", "persons", len(blocks), "text", text)
	return text
}

// truncateProfileText 按字符截断单个人物画像，超长时保留头部。
func truncateProfileText(s string, max int) string {
	runes := []rune(s)
	if max <= 0 || len(runes) <= max {
		return s
	}
	const sep = "…"
	cut := max - len([]rune(sep))
	if cut <= 0 {
		return string(runes[:max])
	}
	return string(runes[:cut]) + sep
}
