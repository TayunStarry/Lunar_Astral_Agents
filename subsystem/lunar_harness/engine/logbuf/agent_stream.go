package logbuf

// agent_stream.go 智能体流式事件与轮次缓冲（由 Lunar Harness 的 syncFetch 流式桥调用）。
// 这里只维护数据与事件通道，不依赖 TUI 渲染。

import (
	"strings"
	"time"
)

// StreamBegin 标记一次模型调用的开始（角色标签由请求头 X-Lunar-Role 提供）
func StreamBegin(role string) {
	streamMu.Lock()
	defer streamMu.Unlock()

	// 上一轮未正常收尾则先落历史
	if currentTurn != nil && currentTurn.Active {
		currentTurn.Active = false
		currentTurn.Phase = PhaseDone
		currentTurn.FinishedAt = time.Now()
		archiveTurnLocked()
	}
	currentTurn = &AgentTurn{Role: role, Active: true, Phase: PhaseThinking, StartedAt: time.Now()}
	emitStream(StreamEvent{Role: role, Kind: KindBegin})
}

// StreamModel 登记本轮实际使用的模型名（由 protocol/agentbase 在解析端点后上报）。
//
// 只写进行中的同角色轮次：模型名是实测值，迟到的上报不能去改历史轮次，
// 否则实况屏会把旧轮次标成新模型。角色不匹配或当前没有进行中轮次时静默忽略。
func StreamModel(role, model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	streamMu.Lock()
	defer streamMu.Unlock()
	if currentTurn != nil && currentTurn.Role == role {
		currentTurn.Model = model
	}
}

// StreamDelta 追加一段流式增量（思考/输出）
func StreamDelta(role string, kind StreamKind, text string) {
	if text == "" {
		return
	}
	streamMu.Lock()
	defer streamMu.Unlock()

	turn := attachTurnLocked(role)
	if turn != nil {
		switch kind {
		case KindThink:
			turn.Thinking = appendTurnText(turn.Thinking, text)
			turn.Phase = PhaseThinking
		case KindContent:
			turn.Content = appendTurnText(turn.Content, text)
			turn.Phase = PhaseOutput
		}
	}
	emitStream(StreamEvent{Role: role, Kind: kind, Text: text})
}

// StreamTool 记录一次工具调用（聚合完成事件：名称 + 参数摘要）
func StreamTool(role, name, args string) {
	streamMu.Lock()
	defer streamMu.Unlock()

	entry := name
	if trimmed := summarizeArgs(args); trimmed != "" {
		entry = name + " " + trimmed
	}
	if turn := attachTurnLocked(role); turn != nil {
		turn.Tools = append(turn.Tools, entry)
		turn.Calls = append(turn.Calls, ToolCall{Name: name, Args: strings.TrimSpace(args), State: "running", At: time.Now()})
		turn.pendingTools++
		turn.Phase = PhaseTool
	}
	emitStream(StreamEvent{Role: role, Kind: KindTool, Text: entry})
}

// attachTurnLocked 把增量/工具挂到**本角色自己的**轮次上（需持有 streamMu）：
// 优先进行中且角色相同的轮次；其次最近归档的同角色轮次（迟到事件）；
// 角色为空时按旧的「当前轮 → 最近一轮」兜底；没有匹配时返回 nil（只发事件，不造轮）。
//
// 为什么必须按角色匹配：记忆合并整理等调用在别的智能体轮次结束之后才发起，
// 过去一律挂到「当前/最近一轮」，于是整段文本被拼进对话者的条目里，实况屏上看不出
// 这是另一次独立的模型调用。按角色隔离后，各智能体只会写自己的条目。
//
// 为什么不在 currentTurn 为空时新建轮次：历史上这样造出来的「幽灵轮次」没有结束事件，
// 实况屏会把它当成永远进行中的一轮（界面上就是一条工具调用挂着"进行中"不下来），
// 而当轮的思考/正文却留在了上一轮里，导出（transcript）也会多出若干只有工具的空轮次。
func attachTurnLocked(role string) *AgentTurn {
	if role == "" {
		if currentTurn != nil {
			return currentTurn
		}
		if n := len(turnHistory); n > 0 {
			return turnHistory[n-1]
		}
		return nil
	}
	if currentTurn != nil && currentTurn.Role == role {
		return currentTurn
	}
	for i := len(turnHistory) - 1; i >= 0; i-- {
		if turnHistory[i].Role == role {
			return turnHistory[i]
		}
	}
	return nil
}

// StreamToolResult 记录工具返回摘要。
// 收到结果说明该工具已执行完，未结束的轮次据此退出「等待工具」。
func StreamToolResult(role, summary string) {
	StreamToolResultFor(role, "", summary)
}

// StreamToolResultFor 按工具名匹配最近一个等待中的调用；name 为空时匹配最近任意调用。
// 同名结果重复上报（例如工具内部已报告、通用循环又兜底报告）不会重复挂载。
func StreamToolResultFor(role, name, summary string) {
	role = strings.TrimSpace(role)
	name = strings.TrimSpace(name)
	streamMu.Lock()
	defer streamMu.Unlock()
	if turn := attachTurnLocked(role); turn != nil {
		matched := -1
		for i := len(turn.Calls) - 1; i >= 0; i-- {
			if turn.Calls[i].State != "running" {
				continue
			}
			if name == "" || turn.Calls[i].Name == name {
				matched = i
				break
			}
		}
		if matched < 0 {
			return
		}
		turn.Calls[matched].Result = summary
		state := "done"
		if strings.Contains(summary, "失败") || strings.Contains(summary, "未生效") || strings.Contains(summary, "错误") || strings.Contains(summary, "未确认") || strings.Contains(summary, "未执行") {
			state = "failed"
		}
		turn.Calls[matched].State = state
		if turn.pendingTools > 0 {
			turn.pendingTools--
		}
		if !turn.Active && turn.pendingTools == 0 {
			turn.Phase = PhaseDone
		}
	}
	emitStream(StreamEvent{Role: role, Kind: KindToolResult, Text: summary})
}

// StreamEnd 标记模型调用结束（落历史轮次）。
//
// 只结束本角色自己的进行中轮次：角色不匹配时不动缓冲（仍发结束事件），
// 避免一个智能体的收尾把另一个智能体还在写的轮次提前归档。
func StreamEnd(role string) {
	streamMu.Lock()
	defer streamMu.Unlock()
	if currentTurn != nil && (role == "" || currentTurn.Role == role) {
		currentTurn.Active = false
		// 有工具还没返回时保留「等待工具」：工具在轮次结束后才真正执行，
		// 若这里直接写「已结束」，实况屏会在长时间工具等待期间显示错误的完成态。
		if currentTurn.pendingTools > 0 {
			currentTurn.Phase = PhaseTool
		} else {
			currentTurn.Phase = PhaseDone
		}
		currentTurn.FinishedAt = time.Now()
		archiveTurnLocked()
		currentTurn = nil
	}
	emitStream(StreamEvent{Role: role, Kind: KindEnd})
}

// archiveTurnLocked 将已结束的当前轮次归档（需持有 streamMu）。
// 同时记账「累计创建轮数」与「因环形上限被淘汰的轮数」：实况屏是环形缓冲，
// 数据导出必须能如实告知"这次导出拿到的是全部还是仅最近一段"。
func archiveTurnLocked() {
	if currentTurn == nil {
		return
	}
	turnCreated++
	turnHistory = append(turnHistory, currentTurn)
	if len(turnHistory) > TurnHistoryCap {
		dropped := len(turnHistory) - TurnHistoryCap
		turnDropped += dropped
		turnHistory = turnHistory[len(turnHistory)-TurnHistoryCap:]
	}
}

// turnStoreInfoLocked 读取轮次缓冲信息（需持有 streamMu）
func turnStoreInfoLocked() TurnStoreInfo {
	return TurnStoreInfo{
		HistoryCap: TurnHistoryCap,
		HistoryLen: len(turnHistory),
		Created:    turnCreated,
		Dropped:    turnDropped,
		TextCap:    0, // 单轮文本不截断（0 表示无上限）
		HasActive:  currentTurn != nil,
	}
}

// snapshotTurnsLocked 取「历史轮次 + 进行中轮次」的切片（需持有 streamMu）
func snapshotTurnsLocked() []*AgentTurn {
	out := make([]*AgentTurn, 0, len(turnHistory)+1)
	out = append(out, turnHistory...)
	if currentTurn != nil {
		out = append(out, currentTurn)
	}
	return out
}

// appendTurnText 追加轮次文本（完整保留，不做截断）
func appendTurnText(existing, addition string) string {
	return existing + addition
}

// emitStream 向 TUI 事件通道投递事件（通道未注册或已满时静默丢弃，轮次缓冲兜底）
func emitStream(evt StreamEvent) {
	streamChMu.RLock()
	ch := streamCh
	streamChMu.RUnlock()
	if ch == nil {
		return
	}
	select {
	case ch <- evt:
	default:
	}
}

// SubscribeStream 注册 TUI 流式事件消费者（返回注销函数；TUI 退出时调用）
func SubscribeStream() (chan StreamEvent, func()) {
	streamChMu.Lock()
	defer streamChMu.Unlock()
	ch := make(chan StreamEvent, EventChanCap)
	streamCh = ch
	return ch, func() {
		streamChMu.Lock()
		defer streamChMu.Unlock()
		if streamCh == ch {
			streamCh = nil
		}
	}
}

// GetTurns 返回历史轮次 + 进行中轮次的渲染数据（旧 → 新）
func GetTurns() []*AgentTurn {
	streamMu.Lock()
	defer streamMu.Unlock()
	return snapshotTurnsLocked()
}

// GetTurnStoreInfo 返回轮次缓冲的容量与淘汰情况
func GetTurnStoreInfo() TurnStoreInfo {
	streamMu.Lock()
	defer streamMu.Unlock()
	return turnStoreInfoLocked()
}

// ResetTurns 清空轮次缓冲与计数（测试或进程内重置用）。
func ResetTurns() {
	streamMu.Lock()
	currentTurn = nil
	turnHistory = nil
	turnCreated = 0
	turnDropped = 0
	streamMu.Unlock()
}

// ==== 模型调用计量器（流式桥在每次调用完成时入账） ====

// RecordModelCall 入账一次实测模型调用：
// agent 为该次调用的智能体标识（原生引擎的 cache_key），promptTokens/completionTokens/cachedTokens
// 来自响应 usage（cachedTokens 表示其中命中提示缓存的输入 token）；
// promptGeneration 为预填充耗时，generation 为生成耗时。
//
// 「运行实况」只呈现实测值：没有 usage 的调用（estimated=true）不进入任何累计，
// 只累加「无用量调用」计数，由界面提示这部分未计入——按字符数估出来的 token
// 与用整轮耗时顶替的速度都不是引擎实测，混进总量会让整张表都不可信。
// 但调用频次统计不受此限：估算调用同样是「这个智能体被叫了一次」。
func RecordModelCall(model, agent string, promptTokens, completionTokens, cachedTokens int64, promptGeneration, generation, firstToken time.Duration, estimated bool) {
	meterMu.Lock()
	recordAgentCallLocked(agent)
	if estimated {
		meterStats.UnmeteredCalls++
		meterDirty = true
		meterMu.Unlock()
		scheduleMeterSave()
		return
	}
	meterStats.Calls++
	meterStats.PromptTokens += promptTokens
	meterStats.CompletionTokens += completionTokens
	meterStats.CachedPromptTokens += cachedTokens
	recordAgentUsageLocked(agent, promptTokens, cachedTokens)
	recordModelUsageLocked(model, completionTokens, generation, firstToken)
	if promptTokens > meterStats.MaxPromptTokens {
		meterStats.MaxPromptTokens = promptTokens
	}
	if completionTokens > meterStats.MaxCompletionTokens {
		meterStats.MaxCompletionTokens = completionTokens
	}
	if promptGeneration > 0 {
		meterStats.PromptNanos += int64(promptGeneration)
		// 只有报告了预填充耗时的调用才计入速度分子：命中缓存的前缀不参与解码。
		if decoded := promptTokens - cachedTokens; decoded > 0 {
			meterStats.PrefillTokens += decoded
		}
	}
	meterStats.GenerationNanos += int64(generation)
	if firstToken > 0 {
		meterStats.LastFirstToken = firstToken
	}
	meterStats.LastCallAt = time.Now()
	meterStats.LastDuration = generation
	meterStats.LastCompletion = completionTokens
	meterDirty = true
	meterMu.Unlock()
	scheduleMeterSave()
}

// recordAgentCallLocked 累加某个智能体的调用次数（调用方需持有 meterMu）。
func recordAgentCallLocked(agent string) {
	agent = normalizeAgent(agent)
	if meterStats.AgentCalls == nil {
		meterStats.AgentCalls = make(map[string]int64, 8)
	}
	meterStats.AgentCalls[agent]++
}

// recordAgentUsageLocked 累加某个智能体的实测 token 用量（调用方需持有 meterMu）。
func recordAgentUsageLocked(agent string, promptTokens, cachedTokens int64) {
	agent = normalizeAgent(agent)
	if meterStats.AgentUsage == nil {
		meterStats.AgentUsage = make(map[string]AgentUsage, 8)
	}
	usage := meterStats.AgentUsage[agent]
	usage.Calls++
	usage.PromptTokens += promptTokens
	usage.CachedPromptTokens += cachedTokens
	meterStats.AgentUsage[agent] = usage
}

// recordModelUsageLocked 按调用时实际路由的模型名累加生成吞吐（调用方需持有 meterMu）。
func recordModelUsageLocked(model string, completionTokens int64, generation, firstToken time.Duration) {
	model = normalizeAgent(model)
	if meterStats.ModelUsage == nil {
		meterStats.ModelUsage = make(map[string]ModelUsage, 4)
	}
	usage := meterStats.ModelUsage[model]
	usage.Calls++
	usage.CompletionTokens += completionTokens
	usage.GenerationNanos += int64(generation)
	if firstToken > 0 {
		usage.LastFirstToken = firstToken
	}
	meterStats.ModelUsage[model] = usage
}

// normalizeAgent 统一智能体标识：空标识归并到 unknown，避免同名键拆成两份。
func normalizeAgent(agent string) string {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return unknownAgent
	}
	return agent
}

// GetModelCallStats 返回计量数据副本（map 一并复制，避免界面读取时与入账并发）。
func GetModelCallStats() ModelCallStats {
	meterMu.Lock()
	defer meterMu.Unlock()
	return cloneModelStats(meterStats)
}

// summarizeArgs 规整工具参数（只去首尾空白，不截断）
//
// 参数里常有中文与转义序列：按字节截断会切出半个 rune（界面上显示为乱码），
// 而工具参数本身是排查问题的关键信息，没有必须截断的理由——折行由渲染层处理。
func summarizeArgs(args string) string {
	return strings.TrimSpace(args)
}
