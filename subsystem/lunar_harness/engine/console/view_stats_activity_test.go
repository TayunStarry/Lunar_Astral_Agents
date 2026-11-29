package console

// view_stats_activity_test.go 「活动」面板与「推理实况」的分工：
// 活动面板只回答「正在做什么」（创作 + 生活），缓存与最近一次调用的代价
// 一律留在调用用量与推理实况，不再挤进创作区。

import (
	"strings"
	"testing"
	"time"
)

// 活动面板只显示创作与生活，不出现缓存或「最近输出」这类单次观测。
func TestStatsActivityPanelKeepsCreateAndLifeOnly(t *testing.T) {
	previous := lifeStatusProvider
	SetLifeStatusProvider(func() string { return "发呆 · 3 分钟前" })
	t.Cleanup(func() { lifeStatusProvider = previous })

	m := appModel{}
	m.stats.snap = Snapshot{
		HasKV: true,
		KV:    KVCacheStats{Entries: 2, ResidentMB: 510, Restored: 3},
		Stats: ModelCallStats{
			Calls: 139, LastCallAt: time.Now(), LastCompletion: 921,
			LastDuration: 12 * time.Second,
		},
	}
	body := strings.Join(m.statsActivityBody(80, 3), "\n")
	for _, want := range []string{"创作", "生活", "发呆"} {
		if !strings.Contains(body, want) {
			t.Fatalf("活动面板应包含 %q:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{"缓存", "KV", "最近", "token"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("活动面板不应出现 %q:\n%s", unwanted, body)
		}
	}

	line := m.statsActivityLine(80)
	if !strings.Contains(line, "生活") {
		t.Fatalf("单行活动摘要也应给生活动态: %s", line)
	}
	if strings.Contains(line, "缓存") || strings.Contains(line, "token") {
		t.Fatalf("单行摘要不应带缓存或 token: %s", line)
	}
}

// 没有注入生活状态时给明确空态，而不是空白。
func TestStatsLifeLineFallback(t *testing.T) {
	previous := lifeStatusProvider
	lifeStatusProvider = nil
	t.Cleanup(func() { lifeStatusProvider = previous })

	if got := lifeStatusLine(); got != "生活状态未接入" {
		t.Fatalf("未注入时应给明确空态，实际 %q", got)
	}
}

// 最近一次调用迁到推理实况：右栏有「最近调用 / 最近输出」，没有调用时给空态。
func TestStatsSpeedRailShowsRecentCall(t *testing.T) {
	stats := ModelCallStats{
		Calls: 3, LastCallAt: time.Now().Add(-2 * time.Minute),
		LastCompletion: 921, LastDuration: 12 * time.Second,
	}
	rows := statsSpeedRailRows(stats)
	joined := ""
	for _, row := range rows {
		joined += row.label + row.value
	}
	if !strings.Contains(joined, "最近调用") || !strings.Contains(joined, "最近输出") {
		t.Fatalf("推理实况应包含最近调用的时间与输出量: %s", joined)
	}
	if !strings.Contains(joined, "921") {
		t.Fatalf("最近输出应显示上一次的输出 token: %s", joined)
	}

	empty := statsSpeedRailRows(ModelCallStats{})
	if len(empty) == 0 || empty[len(empty)-1].value != "尚无" {
		t.Fatalf("没有调用时应给「尚无」空态: %#v", empty)
	}
}

// KV 明细行保留语义三色：正常量走主数值色，过程量走灰色，放弃项才用橙色。
func TestStatsKVRowsStyles(t *testing.T) {
	snap := Snapshot{HasKV: true, KV: KVCacheStats{
		Entries: 2, ResidentMB: 510, Restored: 3, LiveHits: 1,
		Saved: 4, SkipShort: 2, SkipOversize: 1, Evicted: 1,
	}}
	styles := map[string]string{}
	for _, row := range statsKVRows(snap) {
		styles[row.label] = row.style.Render("x")
	}
	if styles["驻留快照"] != valueStyle.Render("x") {
		t.Fatal("驻留快照是当前有效状态，应走主数值色")
	}
	if styles["保存快照"] != dimStyle.Render("x") || styles["未命中"] != dimStyle.Render("x") {
		t.Fatal("保存与未命中是过程量，应走次要灰色")
	}
	if styles["前缀过短"] != warnStyle.Render("x") || styles["超预算"] != warnStyle.Render("x") {
		t.Fatal("放弃项才是异常，应走警告色")
	}
}
