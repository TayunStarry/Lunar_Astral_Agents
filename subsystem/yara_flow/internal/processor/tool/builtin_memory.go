package tool

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/storage"
)

// registerQueryMemory 注册隐藏工具：回想"经历"（情景记忆：之前聊过/发生过的事）。
func (r *BuiltinToolRegistry) registerQueryMemory() {
	r.addTool("query_memory", builtinToolEntry{
		Def: config.ToolDefData{
			Name:        "query_memory",
			Description: "回想群里的经历：之前一起聊过的事、发生过什么、某件事当时的情况；每条都会带上它发生在哪个群、什么时候。\n何时使用：想回忆「最近/以前咱们聊过什么」「那天后来怎么样了」这类往事。\n不要用于：查某人的身份/喜好（用 query_profile）、按关键词跨人找事实（用 query_facts）、要当时的原话（用 search_messages）。",
			Parameters: []config.ToolParamData{
				{Name: "query", Type: "string", Description: "想找的经历，用具体事件或关键词描述：把记得的人名、地点、事件写进去，别只写「之前」「那个」；如「上周那把游戏」「服务器那件事」「10月20日前后聊的那家店」", Required: true},
				{Name: "scope", Type: "string", Description: "范围：group(只看本群，默认)/global(跨所有群)", Required: false},
				{Name: "group_name", Type: "string", Description: "指定看哪个群的经历（群名或群号；不填=当前群）；要跨群时把 scope 设为 global", Required: false},
				{Name: "from", Type: "string", Description: "时间区间起点，RFC3339 绝对时间戳（如 2026-10-07T00:00:00+08:00），按事件时间过滤；与 to 配合使用", Required: false},
				{Name: "to", Type: "string", Description: "时间区间终点，RFC3339 绝对时间戳，格式同 from", Required: false},
				{Name: "order", Type: "string", Description: "排序：relevance(相关度，默认)/time_desc(最近优先)/time_asc(最早优先)", Required: false},
				{Name: "limit", Type: "integer", Description: "返回条数，默认5，最大20", Required: false},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleQueryMemory,
	})
}

func (r *BuiltinToolRegistry) handleQueryMemory(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	query := strings.TrimSpace(getStringArg(args, "query"))
	if query == "" {
		return "", fmt.Errorf("query_memory 需要提供 query 参数")
	}
	limit := parseLimitArg(args, 5, 20)

	scope := strings.ToLower(strings.TrimSpace(getStringArg(args, "scope")))
	groupName := strings.TrimSpace(getStringArg(args, "group_name"))
	order := strings.ToLower(strings.TrimSpace(getStringArg(args, "order")))

	if r.mem == nil {
		return "记忆模块未启用。", nil
	}

	// 范围：默认当前群/当前私聊；填了 group_name 则定向到那个群；
	// scope=global 跨所有群。本地聊天默认只看本地会话，但允许显式跨群。
	memScope := memory.Scope{}
	allScopes := false
	isLocal := false
	if ctx != nil {
		memScope = memory.ScopeFor(ctx.GroupID, ctx.UserID)
	}
	if localScope, ok := localChatScope(ctx); ok {
		isLocal = true
		switch {
		case groupName != "":
			resolved, err := resolveSearchGroup(groupName)
			if err != nil {
				return "", err
			}
			if resolved == "" {
				return fmt.Sprintf("未找到名为「%s」的群。可以传群名或群号。", groupName), nil
			}
			memScope = memory.ScopeFor(resolved, "")
		case scope == "global" || scope == "all":
			allScopes = true
		default:
			memScope = memory.ScopeFor(localScope, ctx.UserID)
		}
	} else if groupName != "" {
		groups, err := storage.FindGroupByName("qq", groupName)
		if err != nil {
			return "", fmt.Errorf("查询群信息失败: %v", err)
		}
		if len(groups) == 0 {
			return fmt.Sprintf("未找到名为「%s」的群。可先用 list_groups 查看可用群名。", groupName), nil
		}
		memScope = memory.ScopeFor(groups[0].GroupID, "")
	}
	if !isLocal && (scope == "global" || scope == "all") {
		allScopes = true
	}

	from, err := parseTimeArg(getStringArg(args, "from"))
	if err != nil {
		return "", fmt.Errorf("from 解析失败: %v", err)
	}
	to, err := parseTimeArg(getStringArg(args, "to"))
	if err != nil {
		return "", fmt.Errorf("to 解析失败: %v", err)
	}

	logger.Sugar.Infow("[内置工具] query_memory", "query", query, "scope", scope, "all_scopes", allScopes, "group", memScope.String(), "order", order, "limit", limit)

	items, err := r.mem.Recall(toolContext(ctx), memory.RecallRequest{
		Query:     query,
		Scope:     memScope,
		AllScopes: allScopes,
		Kinds:     []memory.Kind{memory.KindEpisode},
		TopK:      recallLimit(limit, order),
		From:      from,
		To:        to,
	})
	metrics.RecordMemoryQuery(false, limit)
	if err != nil {
		return "", fmt.Errorf("检索记忆失败: %v", err)
	}
	items = orderAndClip(items, order, limit)
	if len(items) == 0 {
		return "未找到相关经历。如果是在找某句原话、之前发过的链接或某件事的经过，用 search_messages 翻原始聊天记录。", nil
	}
	txt, err := r.mem.RenderLines(toolContext(ctx), items)
	if err != nil || txt == "" {
		return "未找到相关经历。如果是在找某句原话、之前发过的链接或某件事的经过，用 search_messages 翻原始聊天记录。", nil
	}
	return "回想起相关经历：\n" + txt, nil
}

// registerQueryFacts 注册隐藏工具：按关键词跨人查找"事实"（语义记忆）。
// 与 query_profile 的分工：这里按"事"横向找一串人（谁玩原神），画像按"人"纵向聚合（阿红的资料）。
func (r *BuiltinToolRegistry) registerQueryFacts() {
	r.addTool("query_facts", builtinToolEntry{
		Def: config.ToolDefData{
			Name:        "query_facts",
			Description: "按关键词跨人查找事实：一次把相关的人和事都列出来（如搜「原神」→ 谁在玩原神、谁提过原神），每条以「人名：事实」呈现。\n何时使用：想问「都有谁…」「谁会…」「谁玩…」，即按某个话题/事物横向找出相关的人和事。\n不要用于：查某个人的完整资料/喜好（用 query_profile）；要当时的原话（用 search_messages）；要某个群发生过什么（用 query_memory）。",
			Parameters: []config.ToolParamData{
				{Name: "query", Type: "string", Description: "要找的事实关键词，如「原神」「编程语言」「老家」", Required: true},
				{Name: "from", Type: "string", Description: "时间区间起点，RFC3339 绝对时间戳，按事实最近更新时间过滤；与 to 配合使用", Required: false},
				{Name: "to", Type: "string", Description: "时间区间终点，RFC3339 绝对时间戳，格式同 from", Required: false},
				{Name: "order", Type: "string", Description: "排序：relevance(相关度，默认)/time_desc(最近确认优先)/time_asc", Required: false},
				{Name: "limit", Type: "integer", Description: "返回条数，默认8，最大20", Required: false},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleQueryFacts,
	})
}

func (r *BuiltinToolRegistry) handleQueryFacts(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	query := strings.TrimSpace(getStringArg(args, "query"))
	if query == "" {
		return "", fmt.Errorf("query_facts 需要提供 query 参数")
	}
	limit := parseLimitArg(args, 8, 20)
	if r.mem == nil {
		return "记忆模块未启用。", nil
	}

	// 本地聊天默认只看当前用户，避免把其他作用域的隐私带出来；
	// 显式传 global_shared/global/all 才跨作用域。
	if _, ok := localChatScope(ctx); ok {
		scope := strings.ToLower(strings.TrimSpace(getStringArg(args, "scope")))
		if scope != "global_shared" && scope != "global" && scope != "all" {
			profile, err := r.mem.ProfileCard(toolContext(ctx), ctx.UserID, limit)
			if err != nil {
				return "", fmt.Errorf("读取画像失败: %v", err)
			}
			label := "本地记忆当前是隔离的，只能查到当前用户的长期事实："
			if scope == "user_shared" {
				label = "当前用户跨会话共享的事实："
			}
			if profile == "" {
				return "本地记忆当前是隔离的，未找到当前用户的长期事实。要看其他作用域请显式传 scope=global_shared。", nil
			}
			return label + "\n" + profile, nil
		}
	}
	order := strings.ToLower(strings.TrimSpace(getStringArg(args, "order")))

	from, err := parseTimeArg(getStringArg(args, "from"))
	if err != nil {
		return "", fmt.Errorf("from 解析失败: %v", err)
	}
	to, err := parseTimeArg(getStringArg(args, "to"))
	if err != nil {
		return "", fmt.Errorf("to 解析失败: %v", err)
	}

	logger.Sugar.Infow("[内置工具] query_facts", "query", query, "scope", getStringArg(args, "scope"), "order", order, "limit", limit)

	items, err := r.mem.Recall(toolContext(ctx), memory.RecallRequest{
		Query:     query,
		AllScopes: true, // 事实按人聚合，天然跨群
		Kinds:     []memory.Kind{memory.KindFact},
		TopK:      recallLimit(limit, order),
		From:      from,
		To:        to,
	})
	metrics.RecordMemoryQuery(false, limit)
	if err != nil {
		return "", fmt.Errorf("检索记忆失败: %v", err)
	}
	items = orderAndClip(items, order, limit)
	if len(items) == 0 {
		return "未找到相关事实。如果是在找某句原话、之前发过的链接或某件事的经过，用 search_messages 翻原始聊天记录。", nil
	}
	txt, err := r.mem.RenderLines(toolContext(ctx), items)
	if err != nil || txt == "" {
		return "未找到相关事实。如果是在找某句原话、之前发过的链接或某件事的经过，用 search_messages 翻原始聊天记录。", nil
	}
	return "找到相关事实：\n" + txt, nil
}

// registerQueryProfile 注册隐藏工具：查单个人的人物画像（identity/relationship/偏好等）。
func (r *BuiltinToolRegistry) registerQueryProfile() {
	r.addTool("query_profile", builtinToolEntry{
		Def: config.ToolDefData{
			Name:        "query_profile",
			Description: "查询某个人的画像：身份、关系、长期偏好、习惯等（按人纵向聚合）。\n何时使用：需要了解对话对象是谁、有什么喜好和关系，用来决定怎么称呼、怎么接话。\n不要用于：按话题横向找一堆人（用 query_facts）；要原始聊天内容（用 search_messages）。",
			Parameters: []config.ToolParamData{
				{Name: "name", Type: "string", Description: "用户昵称或ID（昵称即可，会自动解析到真人）", Required: true},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleQueryProfile,
	})
}

func (r *BuiltinToolRegistry) handleQueryProfile(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	name := strings.TrimSpace(getStringArg(args, "name"))
	if name == "" {
		if _, ok := localChatScope(ctx); ok && ctx != nil {
			name = strings.TrimSpace(ctx.SenderName)
			if name == "" {
				name = ctx.UserID
			}
		}
	}
	if name == "" {
		return "", fmt.Errorf("query_profile 需要提供 name 参数")
	}
	if r.mem == nil {
		return "记忆模块未启用。", nil
	}

	logger.Sugar.Infow("[内置工具] query_profile", "name", name)

	// 模型给的通常是昵称，先解析成稳定 person_id，再取画像。
	userID := ""
	if _, ok := localChatScope(ctx); ok && ctx != nil {
		if name == strings.TrimSpace(ctx.SenderName) || name == strings.TrimSpace(ctx.UserID) {
			userID = ctx.UserID
		}
	}
	if userID == "" {
		resolved, err := r.mem.ResolvePersonID(toolContext(ctx), name)
		if err != nil {
			return "", fmt.Errorf("解析用户失败: %v", err)
		}
		userID = resolved
	}
	if userID == "" {
		userID = name // 兜底：可能直接给的就是 person_id
	}

	profileTxt, err := r.mem.ProfileCard(toolContext(ctx), userID, 20)
	if err != nil {
		return "", fmt.Errorf("读取画像失败: %v", err)
	}
	if profileTxt == "" {
		return fmt.Sprintf("未找到用户 \"%s\" 的人物画像。", name), nil
	}
	return fmt.Sprintf("用户 \"%s\" 的人物画像：\n%s", name, profileTxt), nil
}

// toolContext 取工具上下文，缺失时退化到 Background，避免各调用点重复判空。
func toolContext(ctx *BuiltinToolContext) context.Context {
	if ctx != nil && ctx.Ctx != nil {
		return ctx.Ctx
	}
	return context.Background()
}

// recallLimit 时间排序时需要先多取一些再按时间重排，否则相关度截断会把时间上更该出现的条目挡掉。
func recallLimit(limit int, order string) int {
	if order != "time_desc" && order != "time_asc" {
		return limit
	}
	n := limit * 4
	if n > 80 {
		n = 80
	}
	return n
}

// orderAndClip 按时间重排后截断到 limit；relevance 保持召回顺序。
func orderAndClip(items []memory.RecallItem, order string, limit int) []memory.RecallItem {
	switch order {
	case "time_desc":
		sort.SliceStable(items, func(i, j int) bool { return items[i].EventTS > items[j].EventTS })
	case "time_asc":
		sort.SliceStable(items, func(i, j int) bool { return items[i].EventTS < items[j].EventTS })
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

// parseTimeArg 解析可选时间参数（RFC3339 等）：空串返回零值 Time；格式错误返回 error。
func parseTimeArg(raw string) (time.Time, error) {
	ms, err := parseAbsoluteTime(raw)
	if err != nil {
		return time.Time{}, err
	}
	if ms == 0 {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms), nil
}
