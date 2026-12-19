package kvcache

// manager_test.go 阶段 0 的行为契约：策略下发、增量记账、水位对账、重启续存。

import (
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// fakeObserver 用可控的 JSON 模拟原生库，不依赖 DLL。
type fakeObserver struct {
	stats      Stats
	models     []modelWatermark
	policy     string
	policyErr  error
	statsCalls atomic.Int64
	invCalls   atomic.Int64
}

func (f *fakeObserver) KVStats() (string, error) {
	f.statsCalls.Add(1)
	raw, err := json.Marshal(f.stats)
	return string(raw), err
}

func (f *fakeObserver) KVInventory() (string, error) {
	f.invCalls.Add(1)
	inv := inventory{Models: append([]modelWatermark(nil), f.models...)}
	raw, err := json.Marshal(inv)
	return string(raw), err
}

func (f *fakeObserver) SetKVPolicy(policyJSON string) error {
	if f.policyErr != nil {
		return f.policyErr
	}
	f.policy = policyJSON
	return nil
}

func newTestManager(t *testing.T, obs *fakeObserver) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kv_catalog.db")
	m, err := Start(obs, Options{Path: path, Interval: time.Hour})
	if err != nil {
		t.Fatalf("启动 KV 目录失败: %v", err)
	}
	t.Cleanup(m.Stop)
	return m, path
}

// TestStartPushesPolicy 启动即下发策略，且把生效策略写进目录。
func TestStartPushesPolicy(t *testing.T) {
	obs := &fakeObserver{}
	m, err := Start(obs, Options{Path: filepath.Join(t.TempDir(), "c.db"), Interval: time.Hour})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer m.Stop()
	if obs.policy == "" {
		t.Fatal("启动后没有向原生侧下发策略")
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(obs.policy), &got); err != nil {
		t.Fatalf("策略不是合法 JSON: %v", err)
	}
	for _, key := range []string{"ram_mib", "vram_mib", "ssd_mib", "ssd_dir", "block_mib",
		"min_capture_tokens", "hit_decay_seconds", "watermark_high", "watermark_hard",
		"persona_pin", "hot_agents", "ttl_priority2_s", "ttl_priority1_s", "ttl_priority0_s"} {
		if _, ok := got[key]; !ok {
			t.Errorf("策略缺少字段 %s", key)
		}
	}
}

// TestCollectAppendsDeltas 累计计数折算成增量流水，不重复记账。
func TestCollectAppendsDeltas(t *testing.T) {
	obs := &fakeObserver{}
	m, _ := newTestManager(t, obs)

	obs.stats = Stats{Saved: 2, SavedMB: 12.5, Restored: 1, RestoredMB: 6.25, LiveHits: 3}
	if err := m.collect(); err != nil {
		t.Fatalf("采集失败: %v", err)
	}
	events, err := m.Events(10)
	if err != nil {
		t.Fatalf("读事件失败: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("期望 3 条流水，得到 %d: %+v", len(events), events)
	}

	// 计数不变：再采一次不应新增流水。
	if err := m.collect(); err != nil {
		t.Fatalf("二次采集失败: %v", err)
	}
	again, err := m.Events(10)
	if err != nil {
		t.Fatalf("读事件失败: %v", err)
	}
	if len(again) != 3 {
		t.Fatalf("计数未变却新增流水: %d", len(again))
	}

	// 只有 saved 增长：只追加一条 saved。
	obs.stats.Saved = 5
	obs.stats.SavedMB = 30
	if err := m.collect(); err != nil {
		t.Fatalf("三次采集失败: %v", err)
	}
	third, err := m.Events(10)
	if err != nil {
		t.Fatalf("读事件失败: %v", err)
	}
	if len(third) != 4 || third[0].Kind != "saved" || third[0].Count != 3 {
		t.Fatalf("增量记账错误: %+v", third)
	}
	if third[0].MB < 17 || third[0].MB > 18 {
		t.Fatalf("增量字节错误: %v", third[0].MB)
	}
}

// TestReconcileMarksGone 消失的指纹标为已消失，重新出现再标回驻留。
func TestReconcileMarksGone(t *testing.T) {
	obs := &fakeObserver{models: []modelWatermark{{Owner: "fp-a", Entries: 2, Bytes: 1024}}}
	m, _ := newTestManager(t, obs)
	if err := m.reconcile(); err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	rows, err := m.Models()
	if err != nil {
		t.Fatalf("读水位失败: %v", err)
	}
	if len(rows) != 1 || !rows[0].Present || rows[0].Entries != 2 {
		t.Fatalf("首次对账错误: %+v", rows)
	}

	obs.models = nil
	if err := m.reconcile(); err != nil {
		t.Fatalf("二次对账失败: %v", err)
	}
	rows, _ = m.Models()
	if len(rows) != 1 || rows[0].Present || rows[0].Entries != 0 || rows[0].Bytes != 0 {
		t.Fatalf("消失后应标为不再驻留: %+v", rows)
	}

	obs.models = []modelWatermark{{Owner: "fp-a", Entries: 1, Bytes: 512}, {Owner: "fp-b", Entries: 4, Bytes: 4096}}
	if err := m.reconcile(); err != nil {
		t.Fatalf("三次对账失败: %v", err)
	}
	rows, _ = m.Models()
	if len(rows) != 2 || !rows[0].Present || rows[0].Entries != 1 || rows[1].Owner != "fp-b" {
		t.Fatalf("重新驻留后错误: %+v", rows)
	}
}

// TestCatalogSurvivesRestart 目录跨进程保留：重启后旧行仍在，并按本轮清单改写驻留位。
func TestCatalogSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kv_catalog.db")
	first := &fakeObserver{models: []modelWatermark{{Owner: "fp-old", Entries: 3, Bytes: 300}}}
	m1, err := Start(first, Options{Path: path, Interval: time.Hour})
	if err != nil {
		t.Fatalf("首次启动失败: %v", err)
	}
	if err := m1.reconcile(); err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	m1.Stop()

	second := &fakeObserver{}
	m2, err := Start(second, Options{Path: path, Interval: time.Hour})
	if err != nil {
		t.Fatalf("二次启动失败: %v", err)
	}
	defer m2.Stop()
	rows, err := m2.Models()
	if err != nil {
		t.Fatalf("读水位失败: %v", err)
	}
	if len(rows) != 1 || rows[0].Owner != "fp-old" || rows[0].Present {
		t.Fatalf("重启后对账应把旧行标为已消失: %+v", rows)
	}
}

// TestReconcileRunsAtLowerCadence 汇总计数按 Interval 采集，全量水位清单按更低的
// ReconcileInterval 对账，避免每 200ms 解析一次全量清单。
func TestReconcileRunsAtLowerCadence(t *testing.T) {
	obs := &fakeObserver{}
	path := filepath.Join(t.TempDir(), "kv_catalog.db")
	m, err := Start(obs, Options{
		Path:              path,
		Interval:          10 * time.Millisecond,
		ReconcileInterval: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	m.Stop()

	stats := obs.statsCalls.Load()
	invs := obs.invCalls.Load()
	// 启动 1 次初始对账 + Stop 收尾 1 次完整采集，期间不应触发全量对账。
	if stats < 5 {
		t.Fatalf("统计轮询次数过少: %d", stats)
	}
	if invs > 2 || invs*2 >= stats {
		t.Fatalf("全量对账未降频: stats=%d inventory=%d", stats, invs)
	}
}

// TestEnsureSchemaRejectsVersionMismatch 版本不符必须报错，不做兼容。
func TestEnsureSchemaRejectsVersionMismatch(t *testing.T) {
	db, err := openCatalog(filepath.Join(t.TempDir(), "kv_catalog.db"))
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	defer db.Close()
	if _, err := ensureSchema(db); err != nil {
		t.Fatalf("首次建表失败: %v", err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("改版本失败: %v", err)
	}
	if _, err := ensureSchema(db); err == nil {
		t.Fatal("版本不符却通过了校验")
	}
}
