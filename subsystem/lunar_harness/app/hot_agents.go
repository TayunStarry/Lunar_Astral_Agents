package app

// hot_agents.go 保留 KV 遥测数据的协议转换；跨调用 KV 快照现仅限人格智能体，
// 非人格子智能体统一作为一次性请求处理。

import (
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// toTelemetryKV 把协议层的 KV 统计转成控制台的呈现结构。
func toTelemetryKV(stats agentbase.KVCacheStats) logbuf.KVStats {
	return logbuf.KVStats{
		Tier:         stats.Tier,
		LiveHits:     stats.LiveHits,
		Saved:        stats.Saved,
		SavedMB:      stats.SavedMB,
		Restored:     stats.Restored,
		RestoredMB:   stats.RestoredMB,
		SkipOversize: stats.SkipOversize,
		SkipShort:    stats.SkipShort,
		SkipMissing:  stats.SkipMissing,
		DroppedBad:   stats.DroppedBad,
		Evicted:      stats.Evicted,
		ResidentMB:   stats.ResidentMB,
		Entries:      stats.Entries,
	}
}
