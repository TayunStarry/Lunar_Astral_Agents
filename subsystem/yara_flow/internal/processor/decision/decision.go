package decision

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
)

// ToolExecutor 工具执行器接口
type ToolExecutor interface {
	ExecuteToolsWithName(decision *types.DecisionResult, msg *platform.ProcessedMessage, toolName string, toolArgs map[string]any) ([]types.ToolResult, error)
	// ExecuteToolsWithNameCtx 带显式工具上下文执行。
	// 规划器必须用它：执行器上的上下文是每个会话共用的可变字段，多群并发时会被别的会话覆盖，
	// 一旦读到别人的快照，工具就会按错的群、错的回复缓冲区执行。
	ExecuteToolsWithNameCtx(bctx *tool.BuiltinToolContext, decision *types.DecisionResult, msg *platform.ProcessedMessage, toolName string, toolArgs map[string]any) ([]types.ToolResult, error)
	SetToolCtxReasoning(reasoning string)
	// GetReplyContextBuffer 获取 inject_reply_context 累积的回复上下文缓冲区（Function Calling 模式使用）
	GetReplyContextBuffer() *types.ReplyContextBuffer
}

// BuiltinToolProvider 内置工具信息接口
type BuiltinToolProvider interface {
	GetDeferredToolNames() []string
	GetToolDefinitions() []config.ToolDefData
}

// ToolEmbedder 工具语义检索所需的向量能力（由记忆系统的 embedder 注入）。
// 未注入时 tool_search 自动退化为纯关键词匹配。
type ToolEmbedder interface {
	Embed(text string) ([]float32, error)
}

// batchToolEmbedder 可选能力：支持批量向量化，缺失时逐条退化。
type batchToolEmbedder interface {
	EmbedBatch(texts []string) ([][]float32, error)
}

// toolVecEntry 单个隐藏工具的向量缓存；sig 为 name+description 签名，描述变化即失效重建。
type toolVecEntry struct {
	sig string
	vec []float32
}

const (
	// deferredSemanticTopK 语义路召回的隐藏工具数量上限。
	deferredSemanticTopK = 5
	// deferredSemanticMinScore 语义路最低余弦相似度，低于该值视为无关，避免噪声工具被注入。
	deferredSemanticMinScore = 0.30
)

type DecisionMaker struct {
	config          *config.Config
	llmProvider     llm.LLMProvider
	toolDefsMu      sync.RWMutex
	toolDefinitions []config.ToolDefData // 全部工具定义（供 PlanFC 工具表与 tool_search 使用）
	allToolDefs     []config.ToolDefData // 同上，向后兼容
	builtinTools    BuiltinToolProvider  // 用于获取 deferred 工具信息

	// 隐藏工具语义检索：注入的向量能力 + 工具描述向量缓存（tool_search 发现用）
	toolEmbedder ToolEmbedder
	toolVecMu    sync.Mutex
	toolVecCache map[string]toolVecEntry

	// 扩展模块异步完成后的临时通知，key=sessionID
	contextNotifications   map[string][]contextNotification
	contextNotificationsMu sync.Mutex
}

// contextNotification 一条注入规划器上下文的临时通知。
// Kind 区分"已完成通知"(notice，只需知悉) 与"待执行任务"(task，需要规划器执行)。
type contextNotification struct {
	Content string
	Kind    string // "notice" | "task"
}

func NewDecisionMaker(cfg *config.Config, llm llm.LLMProvider) *DecisionMaker {
	return &DecisionMaker{
		config:               cfg,
		llmProvider:          llm,
		contextNotifications: make(map[string][]contextNotification),
	}
}

func (dm *DecisionMaker) SetToolDefinitions(tools []config.ToolDefData) {
	dm.toolDefsMu.Lock()
	defer dm.toolDefsMu.Unlock()
	dm.toolDefinitions = tools
}

// SetAllToolDefinitions 设置全部工具定义（含 deferred），供 PlanFC 工具表与 tool_search 使用
func (dm *DecisionMaker) SetAllToolDefinitions(tools []config.ToolDefData) {
	dm.toolDefsMu.Lock()
	defer dm.toolDefsMu.Unlock()
	dm.allToolDefs = tools
}

func (dm *DecisionMaker) SetBuiltinTools(bt BuiltinToolProvider) {
	dm.builtinTools = bt
}

// SetEmbedder 注入向量能力（记忆系统的 embedder），供 tool_search 语义检索隐藏工具。
// 传 nil 表示不启用语义检索，自动退化为关键词匹配。
func (dm *DecisionMaker) SetEmbedder(e ToolEmbedder) {
	dm.toolEmbedder = e
}

// InjectContextNotification 注入上下文通知（"已完成通知"类型，仅需知悉）。
// 扩展模块异步完成任务后通知 Planner。
func (dm *DecisionMaker) InjectContextNotification(sessionID, content string) {
	dm.injectContext(sessionID, contextNotification{Content: content, Kind: "notice"})
}

// InjectContextTask 注入上下文任务（"待执行任务"类型，需要规划器执行）。
// 用于跨群带话等：任务只出现在规划器上下文顶部一次，不进入聊天记录。
func (dm *DecisionMaker) InjectContextTask(sessionID, content string) {
	dm.injectContext(sessionID, contextNotification{Content: content, Kind: "task"})
}

func (dm *DecisionMaker) injectContext(sessionID string, n contextNotification) {
	dm.contextNotificationsMu.Lock()
	defer dm.contextNotificationsMu.Unlock()

	if dm.contextNotifications == nil {
		dm.contextNotifications = make(map[string][]contextNotification)
	}
	dm.contextNotifications[sessionID] = append(dm.contextNotifications[sessionID], n)
}

// GetAndClearNotifications 获取并清除会话的上下文通知
func (dm *DecisionMaker) GetAndClearNotifications(sessionID string) []contextNotification {
	dm.contextNotificationsMu.Lock()
	defer dm.contextNotificationsMu.Unlock()

	notifications := dm.contextNotifications[sessionID]
	delete(dm.contextNotifications, sessionID)
	return notifications
}

// getToolDefinitions 线程安全地读取工具定义（仅可见工具，供规划器 prompt 使用）
func (dm *DecisionMaker) getToolDefinitions() []config.ToolDefData {
	dm.toolDefsMu.RLock()
	defer dm.toolDefsMu.RUnlock()
	return dm.toolDefinitions
}

// getAllToolDefinitions 返回全部工具定义（含 deferred），供 PlanFC 工具表与 tool_search 使用
func (dm *DecisionMaker) getAllToolDefinitions() []config.ToolDefData {
	dm.toolDefsMu.RLock()
	defer dm.toolDefsMu.RUnlock()
	return dm.allToolDefs
}

// findDeferredToolsByQuery 根据 tool_search 的 query 匹配隐藏(deferred)工具，
// 供 PlanFC 在 tool_search 被调用后动态注入到 FC 工具列表，使发现的工具真正可调用。
// 匹配策略：
//  1. 组名命中（Group 双向包含）→ 整组返回（保持既有行为）；
//  2. 否则「关键词路 + 语义路」双路召回，用 RRF(k=60) 融合排名，
//     解决自然语言描述搜不到工具的问题（如"定时任务"→relay_task，"查群友"→list_group_members）。
//
// 语义路依赖注入的 embedder，未注入/失败时自动退化为纯关键词匹配。
func (dm *DecisionMaker) findDeferredToolsByQuery(query string) []config.ToolDefData {
	return dm.findDeferredToolsByQueryFor(query, dm.getAllToolDefinitions())
}

// findDeferredToolsByQueryFor 在给定的全量工具快照里匹配隐藏工具（PlanFC 用，避免读共享字段）。
func (dm *DecisionMaker) findDeferredToolsByQueryFor(query string, all []config.ToolDefData) []config.ToolDefData {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	queryLower := strings.ToLower(query)

	// 收集全部按需工具（deferred）：它们才是 tool_search 能找回、能注入的那一类。
	var deferred []config.ToolDefData
	for _, t := range all {
		if t.Visibility != "deferred" {
			continue
		}
		deferred = append(deferred, t)
	}
	if len(deferred) == 0 {
		return nil
	}

	// 情况一：按工具组命中（一次注册整组，组内任一组名被提到即整组进入）
	if matched := matchDeferredByGroup(deferred, queryLower); len(matched) > 0 {
		return matched
	}

	// 情况二：关键词 + 语义 双路召回后 RRF 融合
	return dm.hybridMatchDeferred(deferred, query)
}

// matchDeferredByGroup 组名双向包含命中时返回该整组工具（保持既有整组注册行为）。
func matchDeferredByGroup(defs []config.ToolDefData, queryLower string) []config.ToolDefData {
	var groups []string
	seenGroup := map[string]bool{}
	for _, t := range defs {
		if t.Group == "" {
			continue
		}
		g := strings.ToLower(t.Group)
		if seenGroup[g] {
			continue
		}
		if strings.Contains(g, queryLower) || strings.Contains(queryLower, g) {
			groups = append(groups, t.Group)
			seenGroup[g] = true
		}
	}
	if len(groups) == 0 {
		return nil
	}

	matchedGroups := map[string]bool{}
	for _, g := range groups {
		matchedGroups[g] = true
	}
	var matched []config.ToolDefData
	for _, t := range defs {
		if matchedGroups[t.Group] {
			matched = append(matched, t)
		}
	}
	return matched
}

// hybridMatchDeferred 关键词路 + 语义路双路召回，RRF 融合后返回隐藏工具。
//
//	关键词路：工具名/描述双向包含 query（query 里直接写了工具名也算命中）；
//	语义路：query 向量与「工具名+描述」向量的余弦，取 topK 且不低于相似度阈值。
func (dm *DecisionMaker) hybridMatchDeferred(defs []config.ToolDefData, query string) []config.ToolDefData {
	queryLower := strings.ToLower(query)

	// ① 关键词路排名
	var kwOrder []string
	for _, t := range defs {
		name := strings.ToLower(t.Name)
		desc := strings.ToLower(t.Description)
		if strings.Contains(name, queryLower) ||
			strings.Contains(queryLower, name) ||
			strings.Contains(desc, queryLower) {
			kwOrder = append(kwOrder, t.Name)
		}
	}

	// ② 语义路排名（embedder 未注入 / 失败时为空，自动退化）
	vecOrder := dm.semanticToolOrder(defs, query)

	if len(kwOrder) == 0 && len(vecOrder) == 0 {
		return nil
	}

	// ③ RRF 融合（k=60）：只按排名融合，规避跨检索模型的分数尺度差异
	const rrfK = 60.0
	rrf := map[string]float64{}
	for i, name := range kwOrder {
		rrf[name] += 1.0 / (rrfK + float64(i+1))
	}
	for i, name := range vecOrder {
		rrf[name] += 1.0 / (rrfK + float64(i+1))
	}

	byName := make(map[string]config.ToolDefData, len(defs))
	for _, t := range defs {
		byName[t.Name] = t
	}
	names := make([]string, 0, len(rrf))
	for name := range rrf {
		names = append(names, name)
	}
	sort.SliceStable(names, func(i, j int) bool {
		if rrf[names[i]] != rrf[names[j]] {
			return rrf[names[i]] > rrf[names[j]]
		}
		return names[i] < names[j]
	})

	out := make([]config.ToolDefData, 0, len(names))
	for _, name := range names {
		if t, ok := byName[name]; ok {
			out = append(out, t)
		}
	}
	return out
}

// semanticToolOrder 语义路召回：query 向量与工具「name+description」向量的余弦，降序取 topK。
// 工具向量按 name+description 签名缓存，只有新增/变更的工具才重新向量化。
func (dm *DecisionMaker) semanticToolOrder(defs []config.ToolDefData, query string) []string {
	if dm.toolEmbedder == nil {
		return nil
	}
	vecs := dm.toolVectors(defs)
	if len(vecs) == 0 {
		return nil
	}
	qvec, err := dm.toolEmbedder.Embed(query)
	if err != nil || len(qvec) == 0 {
		logger.Sugar.Debugw("[工具语义检索] query 向量化失败，降级关键词匹配", "error", err)
		return nil
	}

	type scored struct {
		name string
		cos  float64
	}
	list := make([]scored, 0, len(vecs))
	for name, v := range vecs {
		if len(v) != len(qvec) {
			continue
		}
		list = append(list, scored{name: name, cos: cosineF32(qvec, v)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].cos > list[j].cos })

	order := make([]string, 0, deferredSemanticTopK)
	for _, s := range list {
		if s.cos < deferredSemanticMinScore {
			break
		}
		order = append(order, s.name)
		if len(order) >= deferredSemanticTopK {
			break
		}
	}
	return order
}

// toolVectors 返回 工具名 → 描述向量（name 与 description 一起编码，name 带语义信号）。
// 结果按 name+description 签名缓存，仅对新增/变更工具调用 embedder；失败时返回已缓存的可用部分。
func (dm *DecisionMaker) toolVectors(defs []config.ToolDefData) map[string][]float32 {
	dm.toolVecMu.Lock()
	defer dm.toolVecMu.Unlock()

	if dm.toolVecCache == nil {
		dm.toolVecCache = make(map[string]toolVecEntry, len(defs))
	}

	out := make(map[string][]float32, len(defs))
	var pending []config.ToolDefData
	var pendingSig []string
	for _, t := range defs {
		sig := t.Name + "\x00" + t.Description
		if e, ok := dm.toolVecCache[t.Name]; ok && e.sig == sig && len(e.vec) > 0 {
			out[t.Name] = e.vec
			continue
		}
		pending = append(pending, t)
		pendingSig = append(pendingSig, sig)
	}
	if len(pending) == 0 {
		return out
	}

	texts := make([]string, len(pending))
	for i, t := range pending {
		texts[i] = t.Name + "\n" + t.Description
	}
	vecs, err := dm.embedTexts(texts)
	if err != nil {
		logger.Sugar.Warnw("[工具语义检索] 工具描述向量化失败，降级关键词匹配", "error", err, "count", len(texts))
		return out
	}
	for i, v := range vecs {
		if i >= len(pending) || len(v) == 0 {
			continue
		}
		dm.toolVecCache[pending[i].Name] = toolVecEntry{sig: pendingSig[i], vec: v}
		out[pending[i].Name] = v
	}
	return out
}

// embedTexts 批量向量化；embedder 支持批量则一次调用，否则逐条退化。
func (dm *DecisionMaker) embedTexts(texts []string) ([][]float32, error) {
	if b, ok := dm.toolEmbedder.(batchToolEmbedder); ok {
		return b.EmbedBatch(texts)
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v, err := dm.toolEmbedder.Embed(t)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// cosineF32 计算两个同维向量的余弦相似度（工具语义检索用）。
func cosineF32(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// collectToolGuides 汇总一批工具的 Group * Guide 使用教程（空跳过），供发现注入时拼进当轮消息。
func collectToolGuides(defs []config.ToolDefData) string {
	var b strings.Builder
	for _, t := range defs {
		g := strings.TrimSpace(t.Guide)
		if g == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(g)
	}
	return strings.TrimSpace(b.String())
}

// getDeferredToolDefs 返回隐藏工具定义，规划器通过 tool_search 发现它们
func (dm *DecisionMaker) getDeferredToolDefs() []config.ToolDefData {
	return dm.deferredToolDefs(dm.getToolDefinitions(), dm.getAllToolDefinitions())
}

// deferredToolDefs 在给定快照上计算"可发现的隐藏工具"（PlanFC 用，避免读共享字段）。
func (dm *DecisionMaker) deferredToolDefs(visible, all []config.ToolDefData) []config.ToolDefData {
	visibleNames := make(map[string]bool, len(visible))
	for _, t := range visible {
		visibleNames[t.Name] = true
	}

	var deferred []config.ToolDefData
	for _, t := range all {
		// 只列"可发现"的那一类：deferred 才是 tool_search 能找回、能注入的工具。
		// hidden（如 tool_search 自己）不进清单，否则提示词会自己提示自己。
		if t.Visibility != "deferred" {
			continue
		}
		if !visibleNames[t.Name] {
			deferred = append(deferred, t)
		}
	}
	return deferred
}

func (dm *DecisionMaker) accumulateToolResults(context string, toolResults []types.ToolResult, round int) string {
	var builder strings.Builder
	if context != "" {
		builder.WriteString(context)
		builder.WriteString("\n")
	}
	builder.WriteString(fmt.Sprintf("—— 第%d轮工具执行结果 ——\n", round))
	for _, result := range toolResults {
		builder.WriteString(result.BuildSummary())
		builder.WriteString("\n")
	}
	return builder.String()
}

// decisionsContain 检查 actions 列表中是否包含给定的任一 action
func decisionsContain(actions []string, targets []string) bool {
	for _, a := range actions {
		for _, t := range targets {
			if a == t {
				return true
			}
		}
	}
	return false
}

// ensureToolQueryArg 搜索类工具缺少 query 时从用户消息中提取并清洗
func ensureToolQueryArg(toolName string, toolArgs map[string]any, processedMsg *platform.ProcessedMessage) map[string]any {
	searchTools := map[string]bool{"query_memory": true, "query_facts": true, "web_search": true, "search_messages": true}
	if !searchTools[toolName] {
		return toolArgs
	}
	if toolArgs == nil {
		toolArgs = make(map[string]any)
	}
	if q, _ := toolArgs["query"].(string); q != "" {
		return toolArgs
	}
	// 从用户消息中提取查询词
	query := processedMsg.Content
	if query == "" {
		query = processedMsg.OriginalMessage.Content
	}
	// 简单清洗：去掉开头的称呼前缀和结尾的语气词
	query = cleanSearchFallbackQuery(query)
	if query != "" {
		toolArgs["query"] = query
		logger.Sugar.Infow("[工具兜底] 自动填充 query 参数",
			"tool", toolName, "query", types.Truncate(query, 60))
	}
	return toolArgs
}

// cleanSearchFallbackQuery 对兜底搜索词做简单清洗，去掉常见对话前缀/后缀
func cleanSearchFallbackQuery(raw string) string {
	// 去掉常见称呼前缀（使用 bot 昵称）
	nickname := config.AppConfig.Bot.Nickname
	prefixes := []string{
		nickname + "，", nickname + " ", nickname,
		"哥哥，", "哥哥 ", "哥，", "哥 ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(raw, p) {
			raw = strings.TrimPrefix(raw, p)
			raw = strings.TrimLeft(raw, "，, ")
			break
		}
	}

	// 去掉常见前缀句式
	phrasePrefixes := []string{
		"帮我查一下", "帮我查查", "帮我查", "帮我搜一下", "帮我搜",
		"查一下", "查查", "搜索一下", "搜一下",
		"那", "那个", "那请问",
	}
	for _, p := range phrasePrefixes {
		if strings.HasPrefix(raw, p) {
			raw = strings.TrimPrefix(raw, p)
			break
		}
	}

	// 去掉结尾语气词
	suffixes := []string{"呢", "吧", "哈", "呀", "哦", "啊", "嘛", "呗", "吗", "？", "?"}
	for _, s := range suffixes {
		if strings.HasSuffix(raw, s) {
			raw = strings.TrimSuffix(raw, s)
			raw = strings.TrimRight(raw, "，, ？?")
		}
	}

	return strings.TrimSpace(raw)
}

// truncateForLoop 截断累积上下文，保留基础上下文 + 最近的工具结果
func (dm *DecisionMaker) truncateForLoop(baseContext, accumulatedContext string, maxChars int) string {
	runes := []rune(accumulatedContext)
	if len(runes) <= maxChars {
		return accumulatedContext
	}
	baseRunes := []rune(baseContext)
	keepToolChars := maxChars - len(baseRunes)
	if keepToolChars <= 0 {
		return baseContext
	}
	toolStart := len(runes) - keepToolChars
	if toolStart < 0 {
		toolStart = 0
	}
	return baseContext + "\n" + string(runes[toolStart:])
}

func timeOfDayContext(t time.Time) string {
	hour := t.Hour()
	switch {
	case hour >= 5 && hour < 8:
		return "现在是清晨，新的一天刚开始"
	case hour >= 8 && hour < 12:
		return "现在是上午，精力充沛的时段"
	case hour >= 12 && hour < 14:
		return "现在是中午，午休时间"
	case hour >= 14 && hour < 18:
		return "现在是下午，适合活跃交流"
	case hour >= 18 && hour < 22:
		return "现在是傍晚到晚间，大家放松休息的时间"
	default:
		return "现在是深夜，四周安静下来"
	}
}
