package console

// agent_stream.go 智能体流式事件与轮次缓冲的兼容入口。
// 状态与实现位于 logbuf 子包（debugsnap / server 直接依赖子包），
// 这里保留同名函数供 TUI 视图与既有调用方使用。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logbuf"
)

// StreamBegin 标记一次模型调用的开始（角色标签由请求头 X-Lunar-Role 提供）
func StreamBegin(role string) { logbuf.StreamBegin(role) }

// StreamDelta 追加一段流式增量（思考/输出）
func StreamDelta(role string, kind StreamKind, text string) { logbuf.StreamDelta(role, kind, text) }

// StreamModel 登记本轮实测模型名（实况屏「当前模型」的数据源）
func StreamModel(role, model string) { logbuf.StreamModel(role, model) }

// StreamTool 记录一次工具调用（聚合完成事件：名称 + 参数摘要）
func StreamTool(role, name, args string) { logbuf.StreamTool(role, name, args) }

// StreamToolResult 记录工具返回摘要
func StreamToolResult(role, summary string) { logbuf.StreamToolResult(role, summary) }

// StreamEnd 标记模型调用结束（落历史轮次）
func StreamEnd(role string) { logbuf.StreamEnd(role) }

// SubscribeStream 注册 TUI 流式事件消费者（返回注销函数；TUI 退出时调用）
func SubscribeStream() (chan StreamEvent, func()) { return logbuf.SubscribeStream() }

// GetTurns 返回历史轮次 + 进行中轮次的渲染数据（旧 → 新）
func GetTurns() []*AgentTurn { return logbuf.GetTurns() }

// GetTurnStoreInfo 返回轮次缓冲的容量与淘汰情况
func GetTurnStoreInfo() TurnStoreInfo { return logbuf.GetTurnStoreInfo() }

// RecordModelCall 入账一次模型调用（agent 为智能体标识，用于热点白名单统计）
func RecordModelCall(agent string, promptTokens, completionTokens, cachedTokens int64, promptGeneration, generation time.Duration, estimated bool) {
	logbuf.RecordModelCall(agent, promptTokens, completionTokens, cachedTokens, promptGeneration, generation, estimated)
}

// GetModelCallStats 返回计量数据副本
func GetModelCallStats() ModelCallStats { return logbuf.GetModelCallStats() }

// RebalanceHotAgents 若调用数跨过新的整数百次边界则重排热点智能体名单
// （exclude 用于排除固定重要级的人格智能体；名单为空表示没有候选）
func RebalanceHotAgents(topK int, exclude func(string) bool) ([]string, bool) {
	return logbuf.RebalanceHotAgents(topK, exclude)
}

// AgentCallCounts 各智能体的累计调用次数
func AgentCallCounts() map[string]int64 { return logbuf.AgentCallCounts() }

// RecordKVCache 记录引擎回传的 KV 前缀缓存统计
func RecordKVCache(agent string, stats KVCacheStats) { logbuf.RecordKVCache(agent, logbuf.KVStats(stats)) }

// GetKVCacheStats 返回最近一次的 KV 缓存统计
func GetKVCacheStats() (KVCacheStats, string, time.Time, bool) {
	stats, agent, at, ok := logbuf.KVCacheSnapshot()
	return KVCacheStats(stats), agent, at, ok
}
