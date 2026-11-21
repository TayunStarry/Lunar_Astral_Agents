package memory

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// heuristicState 单个会话的启发式召回节流与缓存。
type heuristicState struct {
	lastRecallAt     time.Time
	lastMessageCount int
	cachedText       string
	cacheExpiresAt   time.Time
}

// heuristicImpressionPrompt 让模型把最近聊天压成一句"印象"，再用印象检索。
// 用印象而不是原始消息做查询，可以避免寒暄和指令词污染召回。
const heuristicImpressionPrompt = `你是聊天印象提炼器。阅读下面的最近聊天，用一句不超过 60 字的中文概括“他们正在聊什么、情绪如何”。只输出这句话，不要解释、不要加引号。`

// BuildHeuristicInjection 根据最近聊天印象自然拉起长期记忆。
// 默认关闭；开启后按窗口、间隔、新增消息数节流，并缓存结果。
func (m *Memory) BuildHeuristicInjection(ctx context.Context, req InjectionRequest) (Injection, error) {
	cfg := m.cfg.Inject.Heuristic
	if !cfg.Enabled || req.Scope.String() == "" || m.chatModel() == nil {
		return skipped(skipDisabled), nil
	}
	total, err := m.scopeMessageCount(ctx, req.Scope)
	if err != nil || total < cfg.WindowSize {
		return skipped(skipNoTrigger), nil
	}

	now := m.now()
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = req.Scope.String()
	}

	m.mu.Lock()
	if m.heuristicStates == nil {
		m.heuristicStates = make(map[string]*heuristicState)
	}
	st := m.heuristicStates[sessionID]
	if st == nil {
		st = &heuristicState{}
		m.heuristicStates[sessionID] = st
	}
	cached, expires := st.cachedText, st.cacheExpiresAt
	lastAt, lastCount := st.lastRecallAt, st.lastMessageCount
	m.mu.Unlock()

	if cached != "" && now.Before(expires) {
		return Injection{Text: cached}, nil
	}
	if lastCount > 0 {
		if cfg.MinIntervalSeconds > 0 && now.Sub(lastAt) < time.Duration(cfg.MinIntervalSeconds)*time.Second {
			return skipped(skipNoTrigger), nil
		}
		if total-lastCount < cfg.MinNewMessages {
			return skipped(skipNoTrigger), nil
		}
	}

	impression, err := m.buildChatImpression(ctx, req.Scope, cfg.WindowSize)
	if err != nil || strings.TrimSpace(impression) == "" {
		return skipped(skipEmpty), nil
	}
	items, err := m.Recall(ctx, RecallRequest{
		Query: impression,
		Scope: req.Scope,
		TopK:  cfg.Limit * 4,
	})
	if err != nil {
		return skipped(skipFailed), err
	}
	text := renderHeuristicMemory(items, cfg.Limit, cfg.MaxChars)

	m.mu.Lock()
	st.lastRecallAt = now
	st.lastMessageCount = total
	st.cachedText = text
	st.cacheExpiresAt = now.Add(time.Duration(cfg.CacheTTLSeconds) * time.Second)
	m.mu.Unlock()

	if text == "" {
		return skipped(skipEmpty), nil
	}
	return Injection{Text: text}, nil
}

// scopeMessageCount 统计该 scope 落库的消息数，用于判断是否达到窗口。
func (m *Memory) scopeMessageCount(ctx context.Context, scope Scope) (int, error) {
	cond, args, ok := messageScopeFilter(scope.String())
	if !ok {
		return 0, nil
	}
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages m WHERE `+cond, args...).Scan(&n)
	return n, err
}

// buildChatImpression 取最近 window 条消息，让抽取模型压成一句聊天印象。
func (m *Memory) buildChatImpression(ctx context.Context, scope Scope, window int) (string, error) {
	cond, args, ok := messageScopeFilter(scope.String())
	if !ok {
		return "", nil
	}
	sqlArgs := append([]any{}, args...)
	sqlArgs = append(sqlArgs, window)
	rows, err := m.db.QueryContext(ctx, `SELECT sender_name, content FROM messages m
		WHERE `+cond+` AND COALESCE(content,'')<>'' ORDER BY m.id DESC LIMIT ?`, sqlArgs...)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var sender, content string
		if err := rows.Scan(&sender, &content); err != nil {
			return "", err
		}
		content = strings.ReplaceAll(strings.ReplaceAll(content, "\r", " "), "\n", " ")
		lines = append(lines, fmt.Sprintf("- %s: %s", sender, truncateRunes(content, 220)))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "", nil
	}
	// 查询按 id 倒序取最新，喂给模型前沿时间正序。
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}

	user := "最近聊天：\n" + strings.Join(lines, "\n") + "\n\n请输出一句聊天印象。"
	out, err := m.callExtractModel(ctx, heuristicImpressionPrompt, user)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// renderHeuristicMemory 渲染启发式注入块，统一用“内部参考”的口径。
func renderHeuristicMemory(items []RecallItem, limit, maxChars int) string {
	if len(items) == 0 || limit <= 0 {
		return ""
	}
	const header = "【启发式记忆-内部参考】\n" +
		"根据最近聊天印象检索到的长期记忆，只用于理解背景，不要逐字复述；与当前对话冲突时，以当前对话为准。"
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n\n")
	used := len([]rune(header)) + 2
	count := 0
	for _, it := range items {
		line := fmt.Sprintf("%d. %s", count+1, truncateRunes(it.Text, 180))
		n := len([]rune(line)) + 1
		if used+n > maxChars {
			break
		}
		used += n
		b.WriteString(line)
		b.WriteString("\n")
		count++
		if count >= limit {
			break
		}
	}
	if count == 0 {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}
