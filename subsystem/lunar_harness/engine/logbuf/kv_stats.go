package logbuf

// kv_stats.go 引擎 KV 前缀缓存的运行统计快照。

import (
	"strings"
	"sync"
	"time"
)

// unknownAgent 调用方没给出智能体标识时的归并键。
const unknownAgent = "unknown"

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