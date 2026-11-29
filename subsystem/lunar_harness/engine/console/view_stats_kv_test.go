package console

// view_stats_kv_test.go 校验 KV 快照段在「调用用量」面板里的呈现：
// 有缓存统计才出现，放不下时整段让位给 token 用量而不是露出半截。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/console/logbuf"
)

func TestStatsUsageBodyShowsKVSectionWhenEnabled(t *testing.T) {
	snap := Snapshot{
		Stats: ModelCallStats{Calls: 12},
		HasKV: true,
		KV:    KVCacheStats{Tier: 2, Entries: 3, ResidentMB: 512, Saved: 4, Restored: 2, LiveHits: 5},
	}
	body := strings.Join(statsUsageBody(72, snap, 0), "\n")
	if !strings.Contains(body, "KV 快照") {
		t.Fatalf("启用缓存时应出现 KV 段:\n%s", body)
	}
	if !strings.Contains(body, "驻留快照") || !strings.Contains(body, "恢复成功") {
		t.Fatalf("KV 段应包含驻留与恢复两项:\n%s", body)
	}
}

func TestStatsUsageBodyOmitsKVWithoutStats(t *testing.T) {
	snap := Snapshot{Stats: ModelCallStats{Calls: 3}}
	body := strings.Join(statsUsageBody(72, snap, 0), "\n")
	if strings.Contains(body, "KV") {
		t.Fatalf("未收到缓存统计时不应出现 KV 段:\n%s", body)
	}
}

func TestStatsUsageBodyCollapsesKVWhenShort(t *testing.T) {
	snap := Snapshot{
		Stats: ModelCallStats{Calls: 12},
		HasKV: true,
		KV:    KVCacheStats{Entries: 2, ResidentMB: 256, Restored: 1},
	}
	// token 用量占 6 行，8 行的面板只留得下「标题行 + 一行摘要」。
	body := strings.Join(statsUsageBody(72, snap, 8), "\n")
	if strings.Contains(body, "KV 快照") {
		t.Fatalf("高度不足时应退化为单行摘要:\n%s", body)
	}
	if !strings.Contains(body, "KV") || !strings.Contains(body, "2 份") {
		t.Fatalf("高度不足时仍应给出单行摘要:\n%s", body)
	}
}

func TestStatsKVLineReportsSkips(t *testing.T) {
	line := statsKVLine(Snapshot{HasKV: true, KV: KVCacheStats{Entries: 1, ResidentMB: 128, Restored: 2, SkipShort: 3}})
	if !strings.Contains(line, "1 份") || !strings.Contains(line, "放弃 3 次") {
		t.Fatalf("摘要应写清驻留份数与放弃次数: %s", line)
	}
	if got := statsKVLine(Snapshot{}); got != "未启用跨调用缓存" {
		t.Fatalf("未启用时应给出明确空态: %s", got)
	}
}

// 保持 logbuf 类型可转换：Snap.KV 与 logbuf.KVStats 是同一份数据。
var _ = logbuf.KVStats{}
