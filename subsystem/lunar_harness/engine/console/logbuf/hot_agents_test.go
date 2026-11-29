package logbuf

// hot_agents_test.go 校验热点智能体名单的自动维护：按调用次数排名、
// 只在跨过整数百次时重排、人格智能体不占名额、名字为空归并到 unknown。

import (
	"testing"
	"time"
)

// seedCalls 直接构造调用计数（绕过 RecordModelCall 的计数门槛）。
func seedCalls(t *testing.T, calls int64, agentCalls map[string]int64) {
	t.Helper()
	meterMu.Lock()
	meterStats.Calls = calls
	meterStats.AgentCalls = agentCalls
	meterStats.HotRebalanceCalls = 0
	meterDirty = false
	meterMu.Unlock()
}

func TestRebalanceOnlyAtHundredBoundaries(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	seedCalls(t, 99, map[string]int64{"dialogue": 60, "a": 20, "b": 19})
	if _, changed := RebalanceHotAgents(3, nil); changed {
		t.Fatal("不足 100 次调用不应重排")
	}

	seedCalls(t, 100, map[string]int64{"dialogue": 60, "a": 20, "b": 10, "c": 10})
	list, changed := RebalanceHotAgents(3, nil)
	if !changed {
		t.Fatal("跨过 100 次应重排")
	}
	if len(list) != 3 || list[0] != "dialogue" || list[1] != "a" {
		t.Fatalf("未按调用次数排名: %v", list)
	}

	// 同一百次区间内不再重排：边界标记已推进到 100，紧接着的 101 次不该再动。
	meterMu.Lock()
	meterStats.Calls = 101
	meterStats.AgentCalls = map[string]int64{"a": 200}
	meterMu.Unlock()
	if _, changed := RebalanceHotAgents(3, nil); changed {
		t.Fatal("同一百次区间内不应重复重排")
	}
}

func TestHotAgentsExcludesPersonaAndRespectsTopK(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	seedCalls(t, 300, map[string]int64{
		"dialogue": 120,
		"crystal":  90,
		"a":        60,
		"b":        40,
		"c":        30,
		"d":        20,
		"e":        10,
	})

	exclude := func(id string) bool { return id == "dialogue" || id == "crystal" }
	list, changed := RebalanceHotAgents(3, exclude)
	if !changed {
		t.Fatal("跨过 200（与 100）的边界应重排")
	}
	want := []string{"a", "b", "c"}
	if len(list) != len(want) {
		t.Fatalf("名额上限应为 3，实际 %v", list)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Fatalf("排名不正确: %v（期望 %v）", list, want)
		}
	}
}

func TestHotAgentsTieBreakIsStable(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	seedCalls(t, 100, map[string]int64{"b": 5, "a": 5, "c": 4})
	list := HotAgents(2, nil)
	if len(list) != 2 || list[0] != "a" || list[1] != "b" {
		t.Fatalf("同次数应按标识升序，实际 %v", list)
	}
}

func TestRebalancePersistsBoundaryMarker(t *testing.T) {
	useTempLocalDir(t)
	resetMeter(t)

	seedCalls(t, 150, map[string]int64{"a": 150})
	if _, changed := RebalanceHotAgents(2, nil); !changed {
		t.Fatal("应有一次重排")
	}
	if at := HotRebalanceAt(); at != 100 {
		t.Fatalf("边界标记应落在整数百次（100），实际 %d", at)
	}
}

func TestKVCacheSnapshotRecordsLatest(t *testing.T) {
	kvMu.Lock()
	saved, savedAgent, savedSeen := kvLatest, kvLatestAgent, kvLatestSeen
	kvLatest = KVStats{}
	kvLatestAgent = ""
	kvLatestSeen = false
	kvMu.Unlock()
	t.Cleanup(func() {
		kvMu.Lock()
		kvLatest, kvLatestAgent, kvLatestSeen = saved, savedAgent, savedSeen
		kvMu.Unlock()
	})

	if _, _, _, ok := KVCacheSnapshot(); ok {
		t.Fatal("未回传时不应标记为已收到")
	}
	RecordKVCache("dialogue", KVStats{Tier: 2, Saved: 3, Restored: 2, SkipShort: 1, Entries: 4, ResidentMB: 512})
	stats, agent, at, ok := KVCacheSnapshot()
	if !ok || agent != "dialogue" {
		t.Fatalf("应记录最近一次回传: ok=%v agent=%q", ok, agent)
	}
	if at.IsZero() || time.Since(at) > time.Minute {
		t.Fatalf("记录时刻不正确: %v", at)
	}
	if stats.Entries != 4 || stats.Restored != 2 || stats.Tier != 2 {
		t.Fatalf("统计字段未保留: %+v", stats)
	}
	if stats.Skipped() != 1 {
		t.Fatalf("放弃计数不正确: %d", stats.Skipped())
	}
}
