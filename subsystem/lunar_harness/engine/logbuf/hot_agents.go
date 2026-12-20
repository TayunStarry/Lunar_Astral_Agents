package logbuf

// hot_agents.go 跨调用保留快照的热点智能体的自动维护。
//
// 「谁能长期占用 KV 快照」不能靠人工猜：子智能体几十个，真正高频的只有少数几个，
// 而且会随使用习惯漂移。这里按调用次数排名，每满 hotAgentRebalanceStep 次模型调用
// 重排一次，只留前 topK 名 —— 名额有上限，热度变了就让位。
//
// 统计口径：
//   - 只数「这个智能体被叫了几次」，不区分是否有实测用量（估算调用同样占用缓存）；
//   - 计数落在 model_stats.json 的 agent_calls 里，重启后接着累加；
//   - hot_rebalance_calls 记录上次重排时的总调用数，避免重启后重复重排。

import (
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// hotAgentRebalanceStep 每累计这么多次模型调用重排一次热点白名单
	hotAgentRebalanceStep = 100
	// defaultHotTopK 未显式配置时的热点名额
	defaultHotTopK = 5
	// unknownAgent 调用方没给出智能体标识时的归并键
	unknownAgent = "unknown"
)

// AgentCallHot 一个智能体的调用热度。
type AgentCallHot struct {
	// Agent 智能体标识（原生引擎的 cache_key）
	Agent string
	// Calls 累计调用次数
	Calls int64
}

// AgentCallCounts 返回各智能体的累计调用次数副本。
func AgentCallCounts() map[string]int64 {
	meterMu.Lock()
	defer meterMu.Unlock()
	out := make(map[string]int64, len(meterStats.AgentCalls))
	for agent, calls := range meterStats.AgentCalls {
		out[agent] = calls
	}
	return out
}

// HotAgents 按调用次数取前 topK 个智能体（exclude 为 nil 时不过滤）。
//
// 排序规则：调用次数降序，次数相同时按标识升序 —— 同名次不会因 map 遍历顺序而抖动。
func HotAgents(topK int, exclude func(string) bool) []string {
	if topK <= 0 {
		topK = defaultHotTopK
	}
	meterMu.Lock()
	list := make([]AgentCallHot, 0, len(meterStats.AgentCalls))
	for agent, calls := range meterStats.AgentCalls {
		if calls <= 0 || agent == "" {
			continue
		}
		if exclude != nil && exclude(agent) {
			continue
		}
		list = append(list, AgentCallHot{Agent: agent, Calls: calls})
	}
	meterMu.Unlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].Calls != list[j].Calls {
			return list[i].Calls > list[j].Calls
		}
		return list[i].Agent < list[j].Agent
	})
	if len(list) > topK {
		list = list[:topK]
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, strings.TrimSpace(item.Agent))
	}
	return out
}

// RebalanceHotAgents 若累计调用数跨过了新的整数百次边界，就重排热点名单。
//
// 返回重排后的名单与「是否发生了重排」：名单为空表示没有任何可用候选，
// 调用方应继续沿用配置里的静态白名单。
func RebalanceHotAgents(topK int, exclude func(string) bool) ([]string, bool) {
	meterMu.Lock()
	calls := meterStats.Calls
	if calls < hotAgentRebalanceStep || calls/hotAgentRebalanceStep <= meterStats.HotRebalanceCalls/hotAgentRebalanceStep {
		meterMu.Unlock()
		return nil, false
	}
	// 记录到当前边界而不是当前值：同一百次区间内不再重复重排。
	meterStats.HotRebalanceCalls = calls - calls%hotAgentRebalanceStep
	meterDirty = true
	meterMu.Unlock()

	scheduleMeterSave()
	agents := HotAgents(topK, exclude)
	if len(agents) == 0 {
		return nil, false
	}
	return agents, true
}

// HotRebalanceAt 上次重排时的累计调用次数（界面与排查用）。
func HotRebalanceAt() int64 {
	meterMu.Lock()
	defer meterMu.Unlock()
	return meterStats.HotRebalanceCalls
}

// ==== 引擎 KV 前缀缓存的运行统计 ====

// KVStats 引擎 KV 前缀缓存的运行统计快照（字段与原生 kv_cache 响应一一对应）。
//
// 这里不复用 protocol/agentbase 的响应结构：console 只做呈现数据，
// 不反向依赖协议层（装配层负责把响应结构拷成这里的副本）。
type KVStats struct {
	Tier         int     `json:"tier"`          // 本次调用的保留档位：2 人格 / 1 热点 / 0 一次性
	LiveHits     int64   `json:"live_hits"`     // 换 key 前就地命中现场 seq 的次数
	Saved        int64   `json:"saved"`         // 惰性保存落成快照的次数
	SavedMB      float64 `json:"saved_mb"`      // 已保存快照的累计体积
	Restored     int64   `json:"restored"`      // 从快照恢复成功的次数
	RestoredMB   float64 `json:"restored_mb"`   // 恢复搬运的累计体积
	SkipOversize int64   `json:"skip_oversize"` // 单份超预算放弃保存
	SkipShort    int64   `json:"skip_short"`    // 公共前缀太短放弃恢复
	SkipMissing  int64   `json:"skip_missing"`  // 无快照回退全量预填充
	DroppedBad   int64   `json:"dropped_bad"`   // 快照与当前上下文不兼容
	Evicted      int64   `json:"evicted"`       // 预算不足被淘汰
	ResidentMB   float64 `json:"resident_mb"`   // 当前驻留快照总体积
	Entries      int     `json:"entries"`       // 当前驻留快照份数
}

// HitRate 恢复命中率（恢复次数 / 需要恢复的次数）。
func (k KVStats) HitRate() float64 {
	need := k.Restored + k.Skipped()
	if need <= 0 {
		return 0
	}
	return float64(k.Restored) / float64(need)
}

// Skipped 需要恢复但放弃的总次数（前缀过短 / 超预算 / 无快照）。
func (k KVStats) Skipped() int64 {
	return k.SkipMissing + k.SkipShort + k.SkipOversize
}

var (
	// kvMu 保护 KV 缓存统计快照
	kvMu sync.Mutex
	// kvLatest 最近一次调用回传的 KV 缓存统计（引擎侧进程级累计值）
	kvLatest KVStats
	// kvLatestAgent 最近一次回传统计的智能体标识
	kvLatestAgent string
	// kvLatestAt 最近一次回传统计的时刻
	kvLatestAt time.Time
	// kvLatestSeen 是否已经收到过统计（引擎未启用缓存时为 false）
	kvLatestSeen bool
)

// RecordKVCache 记录一次引擎回传的 KV 缓存统计。
//
// 引擎回传的是进程级累计值，因此用「最近一次」即可：累计值只会单调增长，
// 旧快照覆盖上来也不会倒退（进程重启时随引擎一起归零）。
func RecordKVCache(agent string, stats KVStats) {
	kvMu.Lock()
	defer kvMu.Unlock()
	kvLatest = stats
	kvLatestAgent = strings.TrimSpace(agent)
	kvLatestAt = time.Now()
	kvLatestSeen = true
}

// KVCacheSnapshot 返回最近一次的 KV 缓存统计；ok=false 表示引擎从未回传过
// （模型未启用跨调用缓存，或本次运行还没有模型调用）。
func KVCacheSnapshot() (stats KVStats, agent string, at time.Time, ok bool) {
	kvMu.Lock()
	defer kvMu.Unlock()
	return kvLatest, kvLatestAgent, kvLatestAt, kvLatestSeen
}

// GetKVCacheStats 返回最近一次的 KV 缓存统计。
func GetKVCacheStats() (stats KVStats, agent string, at time.Time, ok bool) {
	return KVCacheSnapshot()
}
