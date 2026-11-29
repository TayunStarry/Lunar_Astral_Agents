package app

// hot_agents.go 跨调用 KV 快照白名单的自动维护。
//
// 只有人格智能体（月华 dialogue / 琉璃 crystal）的快照是固定保留的；
// 其余子智能体要用上跨轮缓存，必须进「热点名单」。名单不能写死：
// 子智能体几十个，真正高频的只有少数几个，且会随使用习惯漂移。
//
// 这里每次模型调用都尝试重排：每跨过一个整数百次调用才真正重算一次，
// 其余时候只是一次整数比较，开销可以忽略。

import (
	"sort"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	hconfig "LunarSubsystem/LunarHarness/engine/selenode/config"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// refreshHotAgents 若调用数跨过新的整数百次边界，就按调用频次重排热点名单，
// 把 topK 个非人格智能体写进引擎的跨调用保留白名单。
func refreshHotAgents() {
	topK := hconfig.DefaultKVCacheHotAgentsTopK
	agents, changed := console.RebalanceHotAgents(topK, agentinfo.IsPersonaAgent)
	if !changed {
		return
	}
	// 只在名单真的变化时才覆盖运行时配置：主题相同就不必打扰调度层。
	prev := hconfig.RuntimeKVCacheHotAgents()
	if sameAgents(prev, agents) {
		return
	}
	hconfig.SetRuntimeKVCacheHotAgents(agents)
	// 立即推给引擎：模型装载时读的是静态参数，运行中改名单只有推送才生效。
	if err := runtime.SetKVHotAgents(agents); err != nil {
		logger.SubWarn("KV", "热点名单", "推送引擎失败（下次装载时才生效）: %v", err)
	}
	logHotAgents(agents)
}

// logHotAgents 记录一次名单变更（排查「为什么这个智能体没命中」时先看这行）。
func logHotAgents(agents []string) {
	if len(agents) == 0 {
		logger.SubInfo("KV", "热点名单", "清空：没有更高频的非人格智能体")
		return
	}
	logger.SubInfo("KV", "热点名单", "更新为 %s", strings.Join(agents, "、"))
}

// sameAgents 两份名单是否逐项相同（顺序敏感：截断取前 K 名依赖顺序）。
func sameAgents(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	ac := append([]string(nil), a...)
	bc := append([]string(nil), b...)
	sort.Strings(ac)
	sort.Strings(bc)
	for i := range ac {
		if ac[i] != bc[i] {
			return false
		}
	}
	return true
}

// toConsoleKV 把协议层的 KV 统计转成控制台的呈现结构。
func toConsoleKV(stats agentbase.KVCacheStats) console.KVCacheStats {
	return console.KVCacheStats{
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
