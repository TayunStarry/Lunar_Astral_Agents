package kvcache

// manager.go 统一 KV 快照的控制面：策略下发、目录对账、观测轮询。
//
// 数据面在原生库（cpp/kvstore + 各通道的快照表）：谁存、存哪、什么时候删都由
// 原生侧按策略执行，并且给出一致的计数。控制面只做三件事：
//   1. 启动时把策略下发进原生侧（宿主配置 → kvstore::Policy）；
//   2. 每 200ms 取一次汇总计数与逐模型水位，增量写进目录库；
//   3. 提供查询接口给控制台与状态端点，让「KV 用在哪、命中多少」有据可查。
// 阶段 0 不参与任何存删决策，因此开关它不会改变推理结果。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// DefaultInterval 观测轮询周期：与引擎槽位快照、控制台 Tick 同量级。
const DefaultInterval = 200 * time.Millisecond

// DefaultReconcileInterval 逐模型水位清单的全量对账周期。
// 汇总计数按 DefaultInterval 增量采集；水位清单需要拉取并解析全量 JSON，
// 不需要 200ms 粒度，降频为 2 秒既保持近实时展示，又减少后台常驻开销。
const DefaultReconcileInterval = 2 * time.Second

// DefaultCatalogPath 目录库默认位置：database/ 下 .db 系列统一落 database/db/。
const DefaultCatalogPath = "local_data/database/db/kv_catalog.db"

// Observer 原生库提供的 KV 观测与策略接口（*native.Library 满足）。
type Observer interface {
	KVStats() (string, error)
	KVInventory() (string, error)
	SetKVPolicy(policyJSON string) error
}

// Policy 下发给原生侧的快照策略，字段与 cpp/include/kvstore/kv_policy.h 一一对应。
type Policy struct {
	RAMMiB          int64    `json:"ram_mib"`
	VRAMMiB         int64    `json:"vram_mib"`
	SSDMiB          int64    `json:"ssd_mib"`
	SSDDir          string   `json:"ssd_dir"`
	BlockMiB        int64    `json:"block_mib"`
	MinCaptureToken int64    `json:"min_capture_tokens"`
	HitDecaySeconds int64    `json:"hit_decay_seconds"`
	WatermarkHigh   float64  `json:"watermark_high"`
	WatermarkHard   float64  `json:"watermark_hard"`
	PersonaPin      bool     `json:"persona_pin"`
	HotAgents       []string `json:"hot_agents"`
	TTLPriority2S   int64    `json:"ttl_priority2_s"`
	TTLPriority1S   int64    `json:"ttl_priority1_s"`
	TTLPriority0S   int64    `json:"ttl_priority0_s"`
}

// DefaultPolicy 与原生侧默认值一致；宿主没配就按这份下发，避免两边各有一套缺省。
func DefaultPolicy() Policy {
	return Policy{
		RAMMiB:          4096,
		VRAMMiB:         0,
		SSDMiB:          8192,
		BlockMiB:        4,
		MinCaptureToken: 64,
		HitDecaySeconds: 900,
		WatermarkHigh:   0.80,
		WatermarkHard:   0.95,
		PersonaPin:      true,
		TTLPriority2S:   7 * 24 * 3600,
		TTLPriority1S:   2 * 24 * 3600,
		TTLPriority0S:   6 * 3600,
	}
}

// JSON 序列化成原生侧接受的策略文本。
func (p Policy) JSON() (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// Stats 一次汇总读数的结构化形态（与 ht_kv_stats 的 kv_cache 对象同名同义）。
type Stats struct {
	Tier         int     `json:"tier"`
	LiveHits     int64   `json:"live_hits"`
	Saved        int64   `json:"saved"`
	SavedMB      float64 `json:"saved_mb"`
	Restored     int64   `json:"restored"`
	RestoredMB   float64 `json:"restored_mb"`
	SkipOversize int64   `json:"skip_oversize"`
	SkipShort    int64   `json:"skip_short"`
	SkipMissing  int64   `json:"skip_missing"`
	DroppedBad   int64   `json:"dropped_bad"`
	Evicted      int64   `json:"evicted"`
	ResidentMB   float64 `json:"resident_mb"`
	Entries      int     `json:"entries"`
	DiskMB       float64 `json:"disk_mb"`
	DiskEntries  int     `json:"disk_entries"`
}

type inventory struct {
	Models []modelWatermark `json:"models"`
}

// Options 启动参数。
type Options struct {
	// Path 目录库路径；空取 DefaultCatalogPath。
	Path string
	// Policy 下发给原生侧的策略；零值取 DefaultPolicy()。
	Policy Policy
	// Interval 轮询周期；0 取 DefaultInterval。
	Interval time.Duration
	// ReconcileInterval 全量水位对账周期；0 取 DefaultReconcileInterval。
	ReconcileInterval time.Duration
	// Logf 诊断日志；nil 时静默。
	Logf func(format string, args ...any)
}

// Manager 目录与观测的持有者。
type Manager struct {
	obs               Observer
	db                *sql.DB
	interval          time.Duration
	reconcileInterval time.Duration
	logf              func(string, ...any)
	policy            Policy

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once

	mu      sync.Mutex
	last    Stats
	hasLast bool
	// invKey 是最近一次成功写入目录的水位清单快照；与本次一致时跳过一次写事务。
	invKey   string
	invReady bool
}

// Start 打开目录库、下发策略、完成首次对账并开始轮询。
//
// 目录不可用不阻止推理：KV 观测与目录是旁路能力，坏了只损失可观测性，
// 不能让整个引擎启动失败。此时返回的 Manager 为 nil，err 说明原因。
func Start(obs Observer, opt Options) (*Manager, error) {
	if opt.Path == "" {
		opt.Path = DefaultCatalogPath
	}
	if opt.Interval <= 0 {
		opt.Interval = DefaultInterval
	}
	if opt.ReconcileInterval <= 0 {
		opt.ReconcileInterval = DefaultReconcileInterval
	}
	if opt.Policy.RAMMiB == 0 && opt.Policy.SSDMiB == 0 {
		opt.Policy = DefaultPolicy()
	}
	db, err := openCatalog(opt.Path)
	if err != nil {
		return nil, fmt.Errorf("打开 KV 目录失败: %w", err)
	}
	if _, err := ensureSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	m := &Manager{
		obs:               obs,
		db:                db,
		interval:          opt.Interval,
		reconcileInterval: opt.ReconcileInterval,
		logf:              opt.Logf,
		policy:            opt.Policy,
		stop:              make(chan struct{}),
		done:              make(chan struct{}),
	}
	if obs != nil {
		if policyJSON, err := opt.Policy.JSON(); err == nil {
			if err := obs.SetKVPolicy(policyJSON); err != nil {
				m.warnf("KV 策略下发失败: %v", err)
			} else if err := savePolicy(db, policyJSON, time.Now()); err != nil {
				m.warnf("KV 策略入目录失败: %v", err)
			}
		}
		// 首次对账与基线：库里有上一轮的残留行，本次没出现就标为已消失；
		// 计数只建立基线，不产生历史事件（否则每次启动都凭空多一批流水）。
		if err := m.reconcile(); err != nil {
			m.warnf("KV 目录对账失败: %v", err)
		}
		m.baseline()
	}
	go m.loop()
	return m, nil
}

// Stop 停轮询并关闭目录库；可重复调用。
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		close(m.stop)
		<-m.done
		if err := m.db.Close(); err != nil {
			m.warnf("关闭 KV 目录失败: %v", err)
		}
	})
}

// Policy 返回当前下发给原生侧的 KV 快照策略。
func (m *Manager) Policy() Policy {
	if m == nil {
		return DefaultPolicy()
	}
	return m.policy
}

// LastStats 最近一次汇总读数（尚未取到时 ok 为 false）。
func (m *Manager) LastStats() (Stats, bool) {
	if m == nil {
		return Stats{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last, m.hasLast
}

// Models 读取目录里的模型水位。
func (m *Manager) Models() ([]ModelRow, error) {
	if m == nil {
		return nil, fmt.Errorf("KV 目录未启用")
	}
	return loadModels(m.db)
}

// Events 读取最近的事件流水。
func (m *Manager) Events(limit int) ([]EventRow, error) {
	if m == nil {
		return nil, fmt.Errorf("KV 目录未启用")
	}
	return recentEvents(m.db, limit)
}

func (m *Manager) loop() {
	defer close(m.done)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	// Start 已完成首次对账，下一次全量对账在一个对账周期后。
	nextReconcile := time.Now().Add(m.reconcileInterval)
	for {
		select {
		case <-m.stop:
			// 收尾再做一次完整采集：把握手期间的最后一波存取写进流水与水位。
			if err := m.collect(); err != nil {
				m.warnf("KV 观测收尾采集失败: %v", err)
			}
			return
		case <-ticker.C:
			if err := m.collectStats(); err != nil {
				m.warnf("KV 观测采集失败: %v", err)
			}
			if now := time.Now(); !now.Before(nextReconcile) {
				if err := m.reconcile(); err != nil {
					m.warnf("KV 目录对账失败: %v", err)
				}
				nextReconcile = now.Add(m.reconcileInterval)
			}
		}
	}
}

// collect 取一次完整观测：增量写事件并覆盖水位（启动收尾与测试使用）。
func (m *Manager) collect() error {
	if err := m.collectStats(); err != nil {
		return err
	}
	return m.reconcile()
}

// collectStats 取一次汇总计数，把累计计数折算成增量写进流水。
// 逐模型水位清单体积更大，由 loop 按 ReconcileInterval 单独触发 reconcile。
func (m *Manager) collectStats() error {
	if m.obs == nil {
		return nil
	}
	cur, err := m.readStats()
	if err != nil {
		return err
	}
	if events := m.diffLocked(cur); len(events) > 0 {
		if err := appendEvents(m.db, events); err != nil {
			return err
		}
	}
	return nil
}

// baseline 建立计数基线（不产生事件）。
func (m *Manager) baseline() {
	cur, err := m.readStats()
	if err != nil {
		m.warnf("KV 观测基线失败: %v", err)
		return
	}
	m.mu.Lock()
	m.last, m.hasLast = cur, true
	m.mu.Unlock()
}

func (m *Manager) readStats() (Stats, error) {
	raw, err := m.obs.KVStats()
	if err != nil {
		return Stats{}, err
	}
	var cur Stats
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return Stats{}, fmt.Errorf("解析 KV 汇总失败: %w", err)
	}
	return cur, nil
}

// diffLocked 把累计计数折算成本轮增量；同时推进 last。
func (m *Manager) diffLocked(cur Stats) []EventRow {
	now := time.Now()
	m.mu.Lock()
	prev, had := m.last, m.hasLast
	m.last, m.hasLast = cur, true
	m.mu.Unlock()
	if !had {
		return nil
	}
	var events []EventRow
	add := func(kind string, delta int64, mb float64) {
		if delta > 0 {
			events = append(events, EventRow{At: now, Kind: kind, Count: delta, MB: mb})
		}
	}
	add("live_hit", cur.LiveHits-prev.LiveHits, 0)
	add("saved", cur.Saved-prev.Saved, cur.SavedMB-prev.SavedMB)
	add("restored", cur.Restored-prev.Restored, cur.RestoredMB-prev.RestoredMB)
	add("skip_short", cur.SkipShort-prev.SkipShort, 0)
	add("skip_missing", cur.SkipMissing-prev.SkipMissing, 0)
	add("skip_oversize", cur.SkipOversize-prev.SkipOversize, 0)
	add("dropped_bad", cur.DroppedBad-prev.DroppedBad, 0)
	add("evicted", cur.Evicted-prev.Evicted, 0)
	return events
}

// reconcile 用原生侧水位清单覆盖目录。
func (m *Manager) reconcile() error {
	if m.obs == nil {
		return nil
	}
	raw, err := m.obs.KVInventory()
	if err != nil {
		return err
	}
	var inv inventory
	if err := json.Unmarshal([]byte(raw), &inv); err != nil {
		return fmt.Errorf("解析 KV 水位清单失败: %w", err)
	}
	rows := make([]modelWatermark, 0, len(inv.Models))
	for _, item := range inv.Models {
		rows = append(rows, modelWatermark{
			Owner:       item.Owner,
			Entries:     item.Entries,
			Bytes:       item.Bytes,
			DiskEntries: item.DiskEntries,
			DiskBytes:   item.DiskBytes,
		})
	}
	keyRaw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	key := string(keyRaw)
	m.mu.Lock()
	unchanged := m.invReady && m.invKey == key
	m.mu.Unlock()
	if unchanged {
		return nil
	}
	if err := upsertModels(m.db, rows, time.Now()); err != nil {
		return err
	}
	m.mu.Lock()
	m.invKey, m.invReady = key, true
	m.mu.Unlock()
	return nil
}

func (m *Manager) warnf(format string, args ...any) {
	if m != nil && m.logf != nil {
		m.logf(format, args...)
	}
}
