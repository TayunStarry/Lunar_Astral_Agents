package app

// astral_deck.go 将 Astral Deck 以进程内后端接入 Lunar Harness。
//
// 旧 Bubble Tea 控制台不再承载主界面；宿主只保留日志管线、计量与钩子作为
// 遥测数据源，由本文件把真实运行状态、模型槽位、KV、流式轮次、日志与配置
// 投影成 deck/v1 契约，交给 Astral Deck（tcell）渲染与交互。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"LunarSubsystem/AstralDeck/embedded"
	desktopaccess "LunarSubsystem/LunarHarness/agents/desktop/access"
	desktoporch "LunarSubsystem/LunarHarness/agents/desktop/orchestrator"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/proxy"
	"LunarSubsystem/LunarHarness/engine/runmode"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// AstralDeckOptions 主程序启动内嵌终端观测台的选项。
type AstralDeckOptions struct {
	NoColor        bool
	ASCII          bool
	NoMouse        bool
	ReducedMotion  bool
	ExportDir      string
	LogDir         string
	LogSegmentSize int64
	LogRetention   int
	LogMaxBytes    int64
	ReadOnly       bool
}

// AstralOptionsFromConfig 从共享命令行配置构造主程序与纯 AI 服务模式共用的控制台选项。
func AstralOptionsFromConfig() AstralDeckOptions {
	maxLogBytes := int64(config.AstralLogMaxMB) << 20
	if config.AstralLogMaxMB < 0 {
		maxLogBytes = -1
	}
	return AstralDeckOptions{
		NoColor: config.AstralNoColor, ASCII: config.AstralASCII,
		NoMouse: config.AstralNoMouse, ReducedMotion: config.AstralReducedMotion,
		ReadOnly: config.AstralReadOnly, ExportDir: config.AstralExportDir,
		LogDir: config.AstralLogDir, LogSegmentSize: int64(config.AstralLogSegmentMB) << 20,
		LogRetention: config.AstralLogRetentionDays, LogMaxBytes: maxLogBytes,
	}
}

// RunAstralDeck 启动全屏 Astral Deck 并阻塞直至用户退出。
func RunAstralDeck(opts AstralDeckOptions) error {
	opts = normalizeAstralDeckOptions(opts)
	be, err := NewHostDeckBackend(opts)
	if err != nil {
		return err
	}
	defer be.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return embedded.Run(ctx, be, embedded.Options{
		NoColor: opts.NoColor, ASCII: opts.ASCII, NoMouse: opts.NoMouse,
		ReducedMotion: opts.ReducedMotion, ExportDir: opts.ExportDir,
	})
}

// normalizeAstralDeckOptions 补全默认目录：所有运行日志与导出统一扁平落在
// local_data/logs 根目录（不再另建 astral-deck 子目录）。
func normalizeAstralDeckOptions(opts AstralDeckOptions) AstralDeckOptions {
	dataDir := hostLocalDataDir()
	logsDir := filepath.Join(dataDir, "logs")
	if opts.LogDir == "" {
		opts.LogDir = logsDir
	}
	if opts.ExportDir == "" {
		opts.ExportDir = logsDir
	}
	return opts
}

// HostDeckBackend 是 deck/v1 的宿主内嵌后端。
type HostDeckBackend struct {
	start     time.Time
	exportDir string
	logDir    string
	readOnly  bool

	store   *embedded.Store
	exports *embedded.ExportManager

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	syncMu     sync.Mutex
	lastRaw    []logbuf.LogLine
	logVersion uint64

	mu               sync.Mutex
	revision         uint64
	changes          []embedded.Change
	throughput       []float64
	lastThroughputAt time.Time
	modelStates      map[string]string

	proxyErr   string
	proxyOwned bool

	configMu sync.Mutex
	closed   bool
}

// NewHostDeckBackend 创建并启动宿主后端（包含日志同步协程）。
func NewHostDeckBackend(opts AstralDeckOptions) (*HostDeckBackend, error) {
	opts = normalizeAstralDeckOptions(opts)
	b := &HostDeckBackend{
		start:       time.Now(),
		exportDir:   opts.ExportDir,
		logDir:      opts.LogDir,
		readOnly:    opts.ReadOnly,
		modelStates: make(map[string]string),
	}

	var persistErr error
	store, err := embedded.NewPersistentStore(embedded.PersistOptions{
		Dir: opts.LogDir, SegmentBytes: opts.LogSegmentSize,
		RetentionDays: opts.LogRetention, MaxBytes: opts.LogMaxBytes,
	})
	if err != nil {
		persistErr = err
		store = embedded.NewStore()
	}
	b.store = store
	b.exports = embedded.NewExportManager(store, opts.ExportDir, func() *embedded.Snapshot {
		snap, _ := b.Snapshot(context.Background())
		return &snap
	})
	b.ctx, b.cancel = context.WithCancel(context.Background())

	b.syncTelemetryLogs()
	if persistErr != nil {
		b.appendHostEvent(embedded.LevelError, "error", "LOG_PERSIST_FAILED", "deck/host",
			"Astral Deck 日志落盘初始化失败，已降级为内存日志："+persistErr.Error(),
			map[string]any{"dir": opts.LogDir}, true, "日志落盘失败")
	}
	b.appendHostEvent(embedded.LevelInfo, "state", "HOST_DECK_READY", "deck/host",
		"Astral Deck 已接入 Lunar Harness 实时观测面", map[string]any{
			"runtime": runtime.Enabled(), "basic_port": config.BasicPort,
			"log_dir": opts.LogDir,
		}, false, "")

	if config.AutoHTTPSProxy {
		backendPort, proxyPort, ip := b.defaultProxyConfig()
		if err := b.startProxy(backendPort, proxyPort, ip, true); err != nil {
			logger.Error("LunarHarness", "HTTPS 代理自动启动失败: %v", err)
			b.appendHostEvent(embedded.LevelWarn, "error", "PROXY_AUTO_START_FAILED", "deck/proxy",
				"HTTPS 代理自动启动失败："+err.Error(), nil, true, "HTTPS 代理启动失败")
		}
	}

	b.wg.Add(1)
	go b.ingestLoop()
	return b, nil
}

func hostLocalDataDir() string {
	cfgDir := config.ConfigDir()
	parent := filepath.Dir(cfgDir)
	if filepath.Base(parent) == "local_data" {
		return parent
	}
	return "local_data"
}

func (b *HostDeckBackend) ingestLoop() {
	defer b.wg.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-ticker.C:
			b.syncTelemetryLogs()
		}
	}
}

func telemetryLineKey(l logbuf.LogLine) string {
	return l.Time.UTC().Format(time.RFC3339Nano) + "|" + l.Source + "|" + l.Level + "|" + l.Module + "|" + l.Sub + "|" + l.Text
}

// syncTelemetryLogs 将宿主日志管线的增量投影为 deck/v1 日志事件。
func (b *HostDeckBackend) syncTelemetryLogs() {
	b.syncMu.Lock()
	defer b.syncMu.Unlock()
	b.syncTelemetryLogsLocked()
}

func (b *HostDeckBackend) syncTelemetryLogsLocked() {
	lines, version := logbuf.GetLogsWithVersion(logbuf.SourceRaw)
	if version == b.logVersion && len(lines) == len(b.lastRaw) {
		return
	}
	start := 0
	if len(b.lastRaw) > 0 && len(lines) > 0 {
		limit := len(b.lastRaw) - 6
		if limit < 0 {
			limit = 0
		}
		for j := len(b.lastRaw) - 1; j >= limit; j-- {
			key := telemetryLineKey(b.lastRaw[j])
			for i := len(lines) - 1; i >= 0; i-- {
				if telemetryLineKey(lines[i]) == key {
					start = i + 1
					j = limit - 1 // break outer
					break
				}
			}
		}
	}
	for _, line := range lines[start:] {
		b.appendTelemetryLine(line)
	}
	b.lastRaw = append(b.lastRaw[:0], lines...)
	b.logVersion = version
}

func (b *HostDeckBackend) appendTelemetryLine(line logbuf.LogLine) {
	level := strings.ToUpper(strings.TrimSpace(line.Level))
	if level == "" || level == "RAW" {
		level = embedded.LevelInfo
	}
	switch level {
	case embedded.LevelTrace, embedded.LevelDebug, embedded.LevelInfo, embedded.LevelWarn, embedded.LevelError, embedded.LevelFatal:
	default:
		level = embedded.LevelInfo
	}
	component := strings.TrimSpace(line.Module)
	if component == "" {
		component = "LunarHarness"
	}
	if sub := strings.TrimSpace(line.Sub); sub != "" {
		component += "/" + sub
	}
	text := strings.TrimRight(line.Text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	kind := "result"
	code := "HOST_LOG"
	if level == embedded.LevelError || level == embedded.LevelFatal {
		kind = "error"
		code = "HOST_ERROR"
	} else if level == embedded.LevelWarn {
		kind = "state"
		code = "HOST_WARN"
	} else if strings.Contains(text, "失败") || strings.Contains(text, "异常") {
		code = "HOST_FAILURE"
	}
	important := level == embedded.LevelWarn || level == embedded.LevelError || level == embedded.LevelFatal
	reason := ""
	if important {
		reason = "级别 " + level
	}
	attrs := map[string]any{
		"source": line.Source, "module": line.Module,
	}
	if line.Sub != "" {
		attrs["sub"] = line.Sub
	}
	ts := line.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	attribution := logbuf.AttributeAt(ts)
	if attribution.AgentID == "" && attribution.RunID == "" {
		// 行时间略早于轮次开始（模型调用前的前置日志）时按当前时刻再归属一次。
		attribution = logbuf.AttributeAt(time.Now())
	}
	ev := embedded.LogEvent{
		Schema: "log/v1", Timestamp: ts, Level: level, Kind: kind, Code: code,
		Component: component, Message: text, Attrs: attrs,
		Important: important, ImportantReason: reason,
		RunID: attribution.RunID, StepID: attribution.StepID,
		AgentID: attribution.AgentID, ModelID: attribution.ModelID,
	}
	if strings.Contains(text, "\n") {
		ev.Payload = text
		ev.PayloadLines = strings.Count(text, "\n") + 1
	}
	b.store.Append(ev)
}

func (b *HostDeckBackend) appendHostEvent(level, kind, code, component, message string, attrs map[string]any, important bool, reason string) {
	ev := embedded.LogEvent{
		Schema: "log/v1", Timestamp: time.Now(), Level: level, Kind: kind, Code: code,
		Component: component, Message: message, Attrs: attrs,
		Important: important, ImportantReason: reason,
	}
	b.store.Append(ev)
}

func (b *HostDeckBackend) recordChange(kind, target, text, tone string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.changes = append(b.changes, embedded.Change{
		Time: time.Now(), Kind: kind, Target: target, Text: text, Tone: tone,
	})
	if len(b.changes) > 30 {
		b.changes = append([]embedded.Change(nil), b.changes[len(b.changes)-30:]...)
	}
}

func (b *HostDeckBackend) Snapshot(ctx context.Context) (embedded.Snapshot, error) {
	if b.closed {
		return embedded.Snapshot{}, errors.New("宿主后端已关闭")
	}
	b.syncTelemetryLogs()
	now := time.Now()
	ps := logbuf.GetSnapshot()
	snap := embedded.Snapshot{
		Schema:      "deck/v1",
		Seq:         b.store.LatestSeq(),
		GeneratedAt: now,
		Capabilities: embedded.Capabilities{
			Observe: true, Operate: !b.readOnly, Admin: !b.readOnly,
		},
		PureServerMode: runmode.PureServerMode(),
	}
	note := "Lunar Harness 内嵌实时观测面（日志/运行/模型/KV/配置）"
	persist := b.store.Persistence()
	if persist.Enabled {
		note += fmt.Sprintf(" · 日志落盘 %s（%d 段 · 保留 %d 天 / 上限 %d MiB）",
			persist.Dir, persist.Segments, persist.RetentionDays, persist.MaxBytes>>20)
		if persist.LastError != "" {
			note += " · 落盘异常: " + persist.LastError
		}
	} else {
		note += " · 日志仅在内存"
	}
	version := logbuf.BuildVersion()
	if version == "" {
		version = "dev"
	}
	snap.Health = embedded.ServiceHealth{
		Online: true, Version: version, UptimeSeconds: int64(ps.Uptime.Seconds()),
		Endpoint: "http://127.0.0.1:" + strconv.Itoa(config.BasicPort),
		LAN:      config.AllowLAN, StartedAt: b.start, Note: note,
	}
	if snap.Health.UptimeSeconds <= 0 {
		snap.Health.UptimeSeconds = int64(now.Sub(b.start).Seconds())
	}

	snap.Metrics = b.buildMetrics(ps, now)
	snap.Models = b.buildModels(now)
	snap.KV = b.buildKV()
	snap.Network = b.buildNetwork()
	turns := logbuf.GetTurns()
	snap.Runs, snap.Agents = buildRunsAndAgents(turns, now)
	snap.Turns, snap.Trace = buildTurnTraces(turns, logbuf.GetTurnStoreInfo())
	snap.Tasks = b.buildTasks()

	b.mu.Lock()
	b.revision++
	snap.Revision = b.revision
	snap.Changes = append([]embedded.Change(nil), b.changes...)
	b.mu.Unlock()

	entries, err := b.configEntries()
	if err == nil {
		snap.Config = entries
	}
	if persist.Enabled {
		snap.LogStorage = &embedded.LogStorageStatus{
			Persistence: "disk", Dir: persist.Dir, Segments: persist.Segments,
			Bytes: persist.Bytes, MaxBytes: persist.MaxBytes, RetentionDays: persist.RetentionDays,
			DroppedSegments: persist.DroppedSegments, DroppedEvents: persist.DroppedEvents,
			CorruptLines: persist.CorruptLines, LastError: persist.LastError,
		}
	} else {
		snap.LogStorage = &embedded.LogStorageStatus{Persistence: "memory"}
	}
	b.detectModelChanges(snap.Models)
	return snap, nil
}

func (b *HostDeckBackend) detectModelChanges(models []embedded.ModelSlot) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range models {
		prev, seen := b.modelStates[m.Model]
		if seen && prev != m.State {
			tone := "ok"
			if m.State != "loaded" {
				tone = "warn"
			}
			text := "模型 " + m.Model + " 已卸载"
			if m.State == "loaded" {
				text = "模型 " + m.Model + " 已装载"
			}
			b.changes = append(b.changes, embedded.Change{
				Time: time.Now(), Kind: "model", Target: m.Model, Text: text, Tone: tone,
			})
			if len(b.changes) > 30 {
				b.changes = append([]embedded.Change(nil), b.changes[len(b.changes)-30:]...)
			}
		}
		b.modelStates[m.Model] = m.State
	}
}

func (b *HostDeckBackend) buildMetrics(ps logbuf.Snapshot, now time.Time) embedded.Metrics {
	gpuUsed, gpuTotal, _ := hostGPUMemory()
	aiStatus := logbuf.AIServerStatusSnapshot()
	if gpuTotal == 0 && aiStatus.VRAMTotalMB > 0 {
		gpuTotal = int(aiStatus.VRAMTotalMB)
		gpuUsed = int(aiStatus.VRAMUsedMB)
	}
	m := embedded.Metrics{
		GPUUsedMiB: gpuUsed, GPUTotalMiB: gpuTotal,
		RAMUsedMiB: int(ps.WorkingSetMB), RAMTotalMiB: int(ps.WorkingSetMB + ps.SysAvailMB),
		CPUPercent: ps.CPUPercent,
	}
	stats := ps.Stats
	if aiStatus.Stats.Calls > 0 || aiStatus.Stats.UnmeteredCalls > 0 {
		// 完整模式与纯服务器模式共用统一模型调用计量，直接反映当前进程的实时调用统计。
		stats = aiStatus.Stats
	}
	if stats.GenerationNanos > 0 && stats.CompletionTokens > 0 {
		m.TokensPerSec = float64(stats.CompletionTokens) * 1e9 / float64(stats.GenerationNanos)
	}
	if stats.LastFirstToken > 0 {
		m.TTFTMs = float64(stats.LastFirstToken) / 1e6
	}
	if stats.LastDuration > 0 {
		m.P95Ms = float64(stats.LastDuration.Milliseconds())
	}
	if kv, _, _, ok := logbuf.GetKVCacheStats(); ok {
		m.KVHitRate = kv.HitRate()
	}
	// 最近 200 行原始日志中的错误占比。
	raw := b.lastTelemetryLinesSnapshot()
	errs, total := 0, 0
	for i := len(raw) - 1; i >= 0 && total < 200; i-- {
		lv := strings.ToUpper(raw[i].Level)
		if lv == "ERROR" || lv == "FATAL" {
			errs++
		}
		total++
	}
	m.WindowErrors = errs
	if total > 0 {
		m.ErrorRate = float64(errs) / float64(total)
	}
	b.mu.Lock()
	// 60 个采样点覆盖 15 分钟：每 15 秒记录一次，避免轮询频率把窗口压缩成几十秒。
	if b.lastThroughputAt.IsZero() || now.Sub(b.lastThroughputAt) >= 15*time.Second {
		b.throughput = append(b.throughput, m.TokensPerSec)
		if len(b.throughput) > 60 {
			b.throughput = append([]float64(nil), b.throughput[len(b.throughput)-60:]...)
		}
		b.lastThroughputAt = now
	}
	m.Throughput = append([]float64(nil), b.throughput...)
	b.mu.Unlock()
	return m
}

func (b *HostDeckBackend) lastTelemetryLinesSnapshot() []logbuf.LogLine {
	b.syncMu.Lock()
	defer b.syncMu.Unlock()
	return append([]logbuf.LogLine(nil), b.lastRaw...)
}

func hostGPUMemory() (used, total int, device string) {
	raw := runtime.BackendInfo()
	if strings.TrimSpace(raw) == "" {
		raw = runtime.BackendSummary()
	}
	var info struct {
		Selected string `json:"selected"`
		GPU      bool   `json:"gpu"`
		CUDA     *struct {
			Devices []struct {
				Name           string `json:"name"`
				MemoryFreeMiB  int    `json:"memory_free_mib"`
				MemoryTotalMiB int    `json:"memory_total_mib"`
			} `json:"devices"`
		} `json:"cuda"`
	}
	if json.Unmarshal([]byte(raw), &info) != nil {
		return 0, 0, ""
	}
	if info.GPU && info.CUDA != nil && len(info.CUDA.Devices) > 0 {
		d := info.CUDA.Devices[0]
		device = d.Name
		if d.MemoryTotalMiB > 0 {
			total = d.MemoryTotalMiB
			free := max(d.MemoryFreeMiB, 0)
			used = max(total-free, 0)
		}
	}
	return used, total, device
}

func (b *HostDeckBackend) buildModels(now time.Time) []embedded.ModelSlot {
	slots := runtime.SlotSnapshot()
	slotByModel := make(map[string]runtimeSlotInfo)
	for _, s := range slots {
		if strings.TrimSpace(s.Model) == "" {
			continue
		}
		var lastUsed time.Time
		if s.LastUsed != "" {
			if t, err := time.Parse(time.RFC3339, s.LastUsed); err == nil {
				lastUsed = t
			}
		}
		slotByModel[s.Model] = runtimeSlotInfo{slot: s.Slot, loaded: s.Loaded, vramMiB: s.VRAMMiB, lastUsed: lastUsed}
	}
	models := runtime.Models()
	stats := logbuf.GetModelCallStats()
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]embedded.ModelSlot, 0, len(ids))
	covered := make(map[string]bool)
	for _, id := range ids {
		m := models[id]
		info, ok := slotByModel[id]
		if !ok {
			info, ok = slotByModel[m.ID]
		}
		state := "idle"
		if ok && info.loaded {
			state = "loaded"
		}
		slot := m.Slot
		if slot == "" && ok {
			slot = info.slot
		}
		if slot == "" {
			slot = slotForKind(m.Kind)
		}
		ms := embedded.ModelSlot{
			Slot: slot, Model: id, Kind: m.Kind, State: state,
			VRAMMiB:    info.vramMiB,
			ContextMax: m.Ctx, File: m.Model,
			LastUsed: info.lastUsed,
			CPUOnly:  slot == "cpu_tool" || slot == "cpu_align",
			Quant:    "", Sampling: "",
		}
		if used, ok := logbuf.ModelContextUsage(id); ok {
			ms.ContextUsed = int(used)
		}
		if mu, ok := stats.ModelUsage[id]; ok && mu.GenerationNanos > 0 {
			ms.TokensPerSec = mu.SpeedTokensPerSec()
			if mu.LastFirstToken > 0 {
				ms.TTFTMs = float64(mu.LastFirstToken) / 1e6
			}
		} else if id == runtime.DefaultChatModel && stats.GenerationNanos > 0 {
			// 旧计量文件没有模型分项时，主对话模型沿用总吞吐，升级后首次启动也可见。
			ms.TokensPerSec = stats.SpeedTokensPerSec()
			if stats.LastFirstToken > 0 {
				ms.TTFTMs = float64(stats.LastFirstToken) / 1e6
			}
		}
		out = append(out, ms)
		covered[id] = true
		if m.ID != "" {
			covered[m.ID] = true
		}
	}
	// 槽位上有模型但未出现在模型清单（运行期异常或外部注入）时也如实展示。
	for _, s := range slots {
		if s.Model == "" || covered[s.Model] || !s.Loaded {
			continue
		}
		lastUsed := time.Time{}
		if s.LastUsed != "" {
			if t, err := time.Parse(time.RFC3339, s.LastUsed); err == nil {
				lastUsed = t
			}
		}
		out = append(out, embedded.ModelSlot{
			Slot: s.Slot, Model: s.Model, State: "loaded", VRAMMiB: s.VRAMMiB, LastUsed: lastUsed,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].Model < out[j].Model
	})
	_ = now
	return out
}

type runtimeSlotInfo struct {
	slot     string
	loaded   bool
	vramMiB  int
	lastUsed time.Time
}

func slotForKind(kind string) string {
	switch strings.ToLower(kind) {
	case "llm", "vlm", "chat":
		return "gpu_generate"
	case "image", "image_gen", "tts", "audio":
		return "tts"
	case "embedding", "embed":
		return "cpu_align"
	case "tool":
		return "cpu_tool"
	default:
		return "gpu_generate"
	}
}

func (b *HostDeckBackend) buildKV() embedded.KVSummary {
	kv := embedded.KVSummary{}
	if stats, _, _, ok := logbuf.GetKVCacheStats(); ok {
		kv.HitRate = stats.HitRate()
		kv.Entries = stats.Entries
		kv.RAMUsedMiB = int(stats.ResidentMB)
	}
	if cat := runtime.KVCatalog(); cat != nil {
		policy := cat.Policy()
		kv.RAMTotalMiB = int(policy.RAMMiB)
		kv.SSDTotalMiB = int(policy.SSDMiB)
		if policy.MinCaptureToken > 0 || policy.WatermarkHigh > 0 {
			kv.PolicyNote = fmt.Sprintf("准入 %d tok · 水位 %.0f%%/%.0f%% · 块 %dM",
				policy.MinCaptureToken, policy.WatermarkHigh*100, policy.WatermarkHard*100, policy.BlockMiB)
		}
		if st, ok := cat.LastStats(); ok {
			kv.Entries = st.Entries
			kv.DiskEntries = st.DiskEntries
			kv.RAMUsedMiB = int(st.ResidentMB)
			kv.SSDUsedMiB = int(st.DiskMB)
			kv.LiveHits = st.LiveHits
			kv.Saved = st.Saved
			kv.Restored = st.Restored
			kv.Skipped = st.SkipOversize + st.SkipShort + st.SkipMissing
			kv.Evicted = st.Evicted
			kv.DroppedBad = st.DroppedBad
			if kv.HitRate == 0 {
				need := st.Restored + st.SkipOversize + st.SkipShort + st.SkipMissing
				if need > 0 {
					kv.HitRate = float64(st.Restored) / float64(need)
				}
			}
		}
		if rows, err := cat.Models(); err == nil {
			owners := map[string]int{}
			for _, row := range rows {
				name := row.Owner
				if name == "" {
					name = "未命名"
				}
				ramMiB := int((row.Bytes + 1024*1024 - 1) / (1024 * 1024))
				diskMiB := int((row.DiskBytes + 1024*1024 - 1) / (1024 * 1024))
				kv.Models = append(kv.Models, embedded.KVModel{
					Model: name, Owner: row.Owner, RAMEntries: row.Entries, RAMMiB: ramMiB,
					DiskEntries: row.DiskEntries, DiskMiB: diskMiB, Present: row.Present,
				})
				if row.Present {
					owners[name] = row.Entries + row.DiskEntries
				}
			}
			sort.Slice(kv.Models, func(i, j int) bool {
				li := kv.Models[i].RAMMiB + kv.Models[i].DiskMiB
				lj := kv.Models[j].RAMMiB + kv.Models[j].DiskMiB
				if li == lj {
					return kv.Models[i].Model < kv.Models[j].Model
				}
				return li > lj
			})
			for name, count := range owners {
				kv.Owners = append(kv.Owners, embedded.KVOwner{Name: name, Count: count})
			}
			sort.Slice(kv.Owners, func(i, j int) bool {
				if kv.Owners[i].Count == kv.Owners[j].Count {
					return kv.Owners[i].Name < kv.Owners[j].Name
				}
				return kv.Owners[i].Count > kv.Owners[j].Count
			})
		}
		if events, err := cat.Events(800); err == nil {
			cutoff := time.Now().Add(-time.Minute)
			for _, ev := range events {
				if ev.At.Before(cutoff) {
					break
				}
				switch ev.Kind {
				case "live_hit", "restored":
					kv.ReadPerMin += int(ev.Count)
				case "saved":
					kv.WritePerMin += int(ev.Count)
				}
			}
		}
	}
	return kv
}

// buildTurnTraces 把宿主流式轮次投影为「思考」页所需的完整可读内容：
// 思考全文、输出全文与结构化工具调用（名称、参数、结果、状态）不做界面摘要裁剪。
func buildTurnTraces(turns []*logbuf.AgentTurn, info logbuf.TurnStoreInfo) ([]embedded.TurnTrace, embedded.TraceSummary) {
	out := make([]embedded.TurnTrace, 0, len(turns))
	for i, turn := range turns {
		if turn == nil {
			continue
		}
		role := strings.TrimSpace(turn.Role)
		if role == "" {
			role = "未命名角色"
		}
		started := turn.StartedAt
		var dur int64
		if !started.IsZero() {
			end := time.Now()
			if !turn.FinishedAt.IsZero() {
				end = turn.FinishedAt
			}
			if d := end.Sub(started).Milliseconds(); d > 0 {
				dur = d
			}
		}
		phase := strings.TrimSpace(turn.Phase)
		if phase == "" {
			if turn.Active {
				phase = "进行中"
			} else {
				phase = "已结束"
			}
		}
		tr := embedded.TurnTrace{
			ID: fmt.Sprintf("turn-%d", i+1), Role: role, Model: turn.Model,
			Phase: phase, Active: turn.Active, StartedAt: started, FinishedAt: turn.FinishedAt,
			DurationMs: dur,
			Thinking:   turn.Thinking, Content: turn.Content,
		}
		if info.TextCap > 0 {
			tr.ThinkingTruncated = utf8.RuneCountInString(turn.Thinking) >= info.TextCap
			tr.ContentTruncated = utf8.RuneCountInString(turn.Content) >= info.TextCap
		}
		if len(turn.Calls) > 0 {
			for _, c := range turn.Calls {
				tr.Tools = append(tr.Tools, embedded.ToolCallTrace{
					Name: c.Name, Args: c.Args, Result: c.Result, State: c.State, At: c.At,
				})
			}
		} else {
			for _, raw := range turn.Tools {
				raw = strings.TrimSpace(raw)
				if raw == "" {
					continue
				}
				name, args := raw, ""
				if j := strings.IndexAny(raw, " \t"); j > 0 {
					name, args = raw[:j], strings.TrimSpace(raw[j+1:])
				}
				tr.Tools = append(tr.Tools, embedded.ToolCallTrace{Name: name, Args: args, State: "done"})
			}
		}
		out = append(out, tr)
	}
	return out, embedded.TraceSummary{
		HistoryCap: info.HistoryCap, HistoryLen: info.HistoryLen,
		Created: info.Created, Dropped: info.Dropped, TextCap: info.TextCap,
		Available: true,
	}
}

func buildRunsAndAgents(turns []*logbuf.AgentTurn, now time.Time) ([]embedded.RunRecord, []embedded.AgentState) {
	runs := make([]embedded.RunRecord, 0, len(turns))
	type agentAcc struct {
		state embedded.AgentState
		at    time.Time
	}
	agents := make(map[string]*agentAcc)
	for i, turn := range turns {
		if turn == nil {
			continue
		}
		role := strings.TrimSpace(turn.Role)
		if role == "" {
			role = "未命名角色"
		}
		runID := fmt.Sprintf("turn-%d", i+1)
		phase := strings.TrimSpace(turn.Phase)
		if phase == "" {
			if turn.Active {
				phase = "进行中"
			} else {
				phase = "已结束"
			}
		}
		started := turn.StartedAt
		if started.IsZero() {
			started = now
		}
		dur := time.Since(started)
		if !turn.FinishedAt.IsZero() {
			dur = turn.FinishedAt.Sub(started)
		}
		if dur < 0 {
			dur = 0
		}
		status := "done"
		activeStatus := "running"
		errText := ""
		if turn.Active {
			status = "running"
			if strings.Contains(phase, "等待") {
				status = "waiting"
			}
		}
		if strings.Contains(phase, "失败") || strings.Contains(phase, "错误") {
			status = "failed"
			activeStatus = "failed"
			errText = phase
		}
		steps := make([]embedded.Step, 0, 1+len(turn.Tools))
		summary := turnPhaseSummary(turn, phase)
		detail := strings.TrimSpace(turn.Content)
		if detail == "" {
			detail = strings.TrimSpace(turn.Thinking)
		}
		stepStatus := "done"
		if turn.Active && len(turn.Tools) == 0 {
			stepStatus = activeStatus
		}
		steps = append(steps, embedded.Step{
			ID: runID + "-1", RunID: runID, Index: 1, Kind: "model", Name: "模型推理",
			Status: stepStatus, Start: started, DurationMs: dur.Milliseconds(),
			Summary: summary, Detail: clipHostText(detail, 4000), Error: errText,
		})
		for ti, tool := range turn.Tools {
			tool = strings.TrimSpace(tool)
			if tool == "" {
				continue
			}
			idx := ti + 2
			st := "done"
			if turn.Active && ti == len(turn.Tools)-1 && strings.Contains(phase, "工具") {
				st = "running"
			}
			steps = append(steps, embedded.Step{
				ID: fmt.Sprintf("%s-%d", runID, idx), RunID: runID, Index: idx,
				Kind: "tool", Name: hostToolName(tool), Status: st, Start: started,
				Summary: clipHostText(tool, 200), Detail: tool,
			})
		}
		current := len(steps)
		for si := len(steps) - 1; si >= 0; si-- {
			if steps[si].Status == "running" || steps[si].Status == "waiting" || steps[si].Status == "failed" {
				current = si + 1
				break
			}
		}
		evidence := strings.TrimSpace(turn.Content)
		if evidence == "" {
			evidence = strings.TrimSpace(turn.Thinking)
		}
		if evidence == "" {
			evidence = phase
		}
		run := embedded.RunRecord{
			ID: runID, Title: role + " · 模型调用", Kind: "model", Agent: role,
			Status: status, StartedAt: started, DurationMs: dur.Milliseconds(),
			CurrentStep: current, TotalSteps: len(steps), Error: errText,
			Trigger: "宿主流式实况", Steps: steps, CanCancel: turn.Active,
			CanRetry: false, LastEvidence: clipHostText(evidence, 120),
		}
		if !turn.FinishedAt.IsZero() {
			run.FinishedAt = turn.FinishedAt
		}
		runs = append(runs, run)

		acc := agents[role]
		if acc == nil {
			acc = &agentAcc{state: embedded.AgentState{
				Name: role, Kind: hostAgentKind(role), Description: "模型流式轮次（宿主实况）",
			}}
			agents[role] = acc
		}
		if acc.state.LastActive.IsZero() || !started.Before(acc.state.LastActive) {
			acc.state.LastActive = started
			acc.state.Model = turn.Model
			acc.state.Status = status
			acc.state.CurrentRunID = runID
			acc.state.CurrentStep = current
			acc.state.CurrentTotal = len(steps)
			acc.state.Error = errText
			acc.state.MemorySummary = clipHostText(evidence, 100)
			if len(turn.Tools) > acc.state.ToolCount {
				acc.state.ToolCount = len(turn.Tools)
			}
			if len(turn.Tools) > 0 {
				acc.state.LastTool = hostToolName(turn.Tools[len(turn.Tools)-1])
				acc.state.LastToolOK = !turn.Active
			}
		}
	}
	agentList := make([]embedded.AgentState, 0, len(agents))
	for _, acc := range agents {
		agentList = append(agentList, acc.state)
	}
	rank := func(s string) int {
		switch s {
		case "running":
			return 0
		case "waiting":
			return 1
		case "error", "failed":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(agentList, func(i, j int) bool {
		ri, rj := rank(agentList[i].Status), rank(agentList[j].Status)
		if ri != rj {
			return ri < rj
		}
		return agentList[i].LastActive.After(agentList[j].LastActive)
	})
	return runs, agentList
}

func turnPhaseSummary(turn *logbuf.AgentTurn, phase string) string {
	parts := []string{phase}
	if n := len([]rune(strings.TrimSpace(turn.Thinking))); n > 0 {
		parts = append(parts, fmt.Sprintf("思考 %d 字", n))
	}
	if n := len([]rune(strings.TrimSpace(turn.Content))); n > 0 {
		parts = append(parts, fmt.Sprintf("输出 %d 字", n))
	}
	if len(turn.Tools) > 0 {
		parts = append(parts, fmt.Sprintf("工具 %d 次", len(turn.Tools)))
	}
	return strings.Join(parts, " · ")
}

func hostToolName(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.IndexAny(s, "(（:： "); i > 0 {
		s = s[:i]
	}
	if s == "" {
		return "工具调用"
	}
	if len([]rune(s)) > 32 {
		s = string([]rune(s)[:32])
	}
	return s
}

func hostAgentKind(role string) string {
	lower := strings.ToLower(role)
	if strings.Contains(role, "对话") || strings.Contains(role, "月华") || strings.Contains(lower, "lunar") || strings.Contains(lower, "crystal") {
		return "persona"
	}
	if strings.Contains(role, "记忆") || strings.Contains(role, "生活") || strings.Contains(role, "记忆者") {
		return "background"
	}
	return "tool"
}

func clipHostText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

// ---- 日志查询与导出 ----

func (b *HostDeckBackend) LatestSeq(ctx context.Context) (uint64, error) {
	b.syncTelemetryLogs()
	return b.store.LatestSeq(), nil
}

func (b *HostDeckBackend) QueryLogs(ctx context.Context, q embedded.LogQuery) (embedded.LogQueryResult, error) {
	b.syncTelemetryLogs()
	return b.store.Query(q), nil
}

func (b *HostDeckBackend) StartExport(ctx context.Context, spec embedded.ExportSpec) (embedded.ExportJob, error) {
	job, err := b.exports.Start(ctx, spec)
	if err != nil {
		return job, err
	}
	b.appendHostEvent(embedded.LevelInfo, "audit", "EXPORT_STARTED", "deck/export",
		"已创建日志导出任务 "+job.ID, map[string]any{"format": spec.Format, "scope": spec.ScopeLabel}, false, "")
	return job, nil
}

func (b *HostDeckBackend) ListExports(ctx context.Context) ([]embedded.ExportJob, error) {
	return b.exports.List(), nil
}

func (b *HostDeckBackend) CancelExport(ctx context.Context, id string) error {
	if err := b.exports.Cancel(id); err != nil {
		return err
	}
	b.appendHostEvent(embedded.LevelInfo, "audit", "EXPORT_CANCELLED", "deck/export",
		"已取消日志导出任务 "+id, nil, false, "")
	return nil
}

// ---- 配置读取 / 预览 / 应用 ----

func (b *HostDeckBackend) configEntries() ([]embedded.ConfigEntry, error) {
	var out []embedded.ConfigEntry
	for _, name := range config.EditableConfigNames {
		rawFile := filepath.Join(config.ConfigDir(), name+".yaml")
		raw, err := os.ReadFile(rawFile)
		if err != nil {
			continue
		}
		jsonDoc, err := config.YAMLToJSON(raw)
		if err != nil {
			continue
		}
		doc, err := decodeHostJSON(jsonDoc)
		if err != nil {
			continue
		}
		comments := map[string]string{}
		if items, err := config.DescribeConfigItems(raw); err == nil {
			for _, it := range items {
				comments[it.Path] = it.Comment
			}
		}
		source := "config/" + name + ".yaml"
		if m, ok := doc.(map[string]any); ok {
			flattenHostConfig(&out, name, "", m, comments, source)
		} else {
			out = append(out, embedded.ConfigEntry{
				Path: name, Group: name, Description: "整体配置文档（数组）", Kind: "list",
				Value: doc, Source: source, Effect: "next",
			})
		}
	}
	return out, nil
}

func flattenHostConfig(out *[]embedded.ConfigEntry, name, prefix string, m map[string]any, comments map[string]string, source string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if child, ok := v.(map[string]any); ok && len(child) > 0 {
			flattenHostConfig(out, name, p, child, comments, source)
			continue
		}
		fullPath := name + "." + p
		secret := hostSecretKey(p)
		val := v
		if secret {
			if s, ok := v.(string); ok && s != "" {
				val = "••••"
			}
		}
		effect := "next"
		if configPathNeedsRestart(p) {
			effect = "restart"
		} else if p == "system.pure_server_mode" {
			effect = "hot"
		}
		*out = append(*out, embedded.ConfigEntry{
			Path: fullPath, Group: name, Description: comments[p],
			Kind: hostValueKind(v), Value: val, Source: source, Effect: effect,
			Secret: secret,
		})
	}
}

// configPathNeedsRestart 判断配置项是否必须重启宿主后才会生效。
// live 配置页与写回计划共用同一判定，避免两处漂移。
func configPathNeedsRestart(p string) bool {
	return strings.Contains(p, "basic_port") ||
		strings.Contains(p, "allow_lan") ||
		strings.Contains(p, "proxy_port") ||
		p == "system.developer" ||
		p == "system.auto_https_proxy"
}

func hostSecretKey(p string) bool {
	l := strings.ToLower(p)
	for _, token := range []string{"password", "secret", "token", "api_key", "apikey", "cookie"} {
		if strings.Contains(l, token) {
			return true
		}
	}
	return false
}

func hostValueKind(v any) string {
	switch v := v.(type) {
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return "float"
		}
		return "int"
	case float64:
		if float64(int64(v)) == v {
			return "int"
		}
		return "float"
	case int64, int:
		return "int"
	case []any:
		return "list"
	default:
		return "string"
	}
}

func decodeHostJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return normalizeHostNumbers(doc), nil
}

func normalizeHostNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		for k, item := range t {
			t[k] = normalizeHostNumbers(item)
		}
		return t
	case []any:
		for i, item := range t {
			t[i] = normalizeHostNumbers(item)
		}
		return t
	default:
		return v
	}
}

func cloneHostValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = cloneHostValue(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = cloneHostValue(item)
		}
		return out
	default:
		return v
	}
}

func splitHostConfigPath(key string) (name, rest string, err error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", errors.New("配置路径为空")
	}
	parts := strings.SplitN(key, ".", 2)
	name = parts[0]
	if !config.IsEditableConfig(name) {
		return "", "", fmt.Errorf("不支持的配置项：%s", name)
	}
	if len(parts) == 2 {
		rest = parts[1]
	}
	return name, rest, nil
}

func hostGetPath(doc any, rest string) (any, bool) {
	if rest == "" {
		return doc, true
	}
	cur := doc
	for _, part := range strings.Split(rest, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, ok := m[part]
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func hostSetPath(doc any, rest string, value any) (any, error) {
	if rest == "" {
		return value, nil
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, errors.New("配置文档根节点必须是对象")
	}
	parts := strings.Split(rest, ".")
	cur := m
	for i, part := range parts {
		if i == len(parts)-1 {
			cur[part] = value
			return m, nil
		}
		next, exists := cur[part]
		if !exists || next == nil {
			child := map[string]any{}
			cur[part] = child
			cur = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("配置项 %s 的上级不是对象", rest)
		}
		cur = child
	}
	return m, nil
}

type hostConfigDoc struct {
	name     string
	rawFile  string
	original []byte
	oldDoc   any
	newDoc   any
	changed  bool
}

type hostConfigPlan struct {
	docs         map[string]*hostConfigDoc
	order        []string
	changes      []embedded.ConfigChange
	errors       []string
	needsRestart bool
}

func (b *HostDeckBackend) planConfig(drafts map[string]any) hostConfigPlan {
	plan := hostConfigPlan{docs: make(map[string]*hostConfigDoc)}
	keys := make([]string, 0, len(drafts))
	for k := range drafts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		name, rest, err := splitHostConfigPath(key)
		if err != nil {
			plan.errors = append(plan.errors, err.Error())
			continue
		}
		doc := plan.docs[name]
		if doc == nil {
			rawFile := filepath.Join(config.ConfigDir(), name+".yaml")
			raw, err0 := os.ReadFile(rawFile)
			if err0 != nil {
				plan.errors = append(plan.errors, fmt.Sprintf("读取 %s 失败：%v", name, err0))
				continue
			}
			jsonDoc, err0 := config.YAMLToJSON(raw)
			if err0 != nil {
				plan.errors = append(plan.errors, fmt.Sprintf("解析 %s 失败：%v", name, err0))
				continue
			}
			orig, err0 := decodeHostJSON(jsonDoc)
			if err0 != nil {
				plan.errors = append(plan.errors, fmt.Sprintf("解析 %s 失败：%v", name, err0))
				continue
			}
			doc = &hostConfigDoc{
				name: name, rawFile: rawFile, original: raw,
				oldDoc: orig, newDoc: cloneHostValue(orig),
			}
			plan.docs[name] = doc
			plan.order = append(plan.order, name)
		}
		oldVal, _ := hostGetPath(doc.oldDoc, rest)
		newVal, err := hostSetPath(doc.newDoc, rest, drafts[key])
		if err != nil {
			plan.errors = append(plan.errors, err.Error())
			continue
		}
		doc.newDoc = newVal
		doc.changed = true
		effect := "next"
		if configPathNeedsRestart(rest) {
			effect = "restart"
			plan.needsRestart = true
		} else if rest == "system.pure_server_mode" {
			effect = "hot"
		}
		plan.changes = append(plan.changes, embedded.ConfigChange{
			Path: key, OldValue: oldVal, NewValue: drafts[key],
			OldText: hostFormatValue(oldVal), NewText: hostFormatValue(drafts[key]),
			Source: "config/" + name + ".yaml", Effect: effect,
		})
	}
	for _, name := range plan.order {
		doc := plan.docs[name]
		if !doc.changed {
			continue
		}
		rawJSON, err := json.Marshal(doc.newDoc)
		if err != nil {
			plan.errors = append(plan.errors, fmt.Sprintf("%s 编码失败：%v", name, err))
			continue
		}
		switch name {
		case "general":
			if err := config.ValidateGeneral(rawJSON); err != nil {
				plan.errors = append(plan.errors, err.Error())
			}
		case "layout":
			if _, ok := doc.newDoc.([]any); !ok {
				plan.errors = append(plan.errors, "layout 必须是数组")
			}
		}
	}
	return plan
}

func hostFormatValue(v any) string {
	if v == nil {
		return "null"
	}
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func (b *HostDeckBackend) PreviewConfig(ctx context.Context, drafts map[string]any) (embedded.ConfigPreview, error) {
	b.configMu.Lock()
	defer b.configMu.Unlock()
	plan := b.planConfig(drafts)
	return embedded.ConfigPreview{
		Changes: plan.changes, Valid: len(plan.errors) == 0,
		Errors: plan.errors, NeedsRestart: plan.needsRestart,
	}, nil
}

func (b *HostDeckBackend) ApplyConfig(ctx context.Context, drafts map[string]any) (embedded.ConfigApplyResult, error) {
	b.configMu.Lock()
	defer b.configMu.Unlock()
	if b.readOnly {
		return embedded.ConfigApplyResult{}, errors.New("当前会话为只读模式，不能写入配置")
	}
	plan := b.planConfig(drafts)
	res := embedded.ConfigApplyResult{
		NeedsRestart: plan.needsRestart,
		Preview: embedded.ConfigPreview{
			Changes: plan.changes, Valid: len(plan.errors) == 0,
			Errors: plan.errors, NeedsRestart: plan.needsRestart,
		},
	}
	if len(plan.errors) > 0 {
		res.Message = "配置校验失败：" + strings.Join(plan.errors, "；")
		return res, nil
	}
	backupDir := filepath.Join(config.ConfigDir(), "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return res, fmt.Errorf("创建配置备份目录失败：%w", err)
	}
	stamp := time.Now().Format("20060102-150405.000")
	applied := 0
	for _, name := range plan.order {
		doc := plan.docs[name]
		if !doc.changed {
			continue
		}
		backup := filepath.Join(backupDir, fmt.Sprintf("%s-%s.yaml", name, stamp))
		if err := os.WriteFile(backup, doc.original, 0o644); err != nil {
			res.Message = fmt.Sprintf("备份 %s 失败：%v", name, err)
			return res, nil
		}
		rawJSON, err := json.Marshal(doc.newDoc)
		if err != nil {
			res.Message = fmt.Sprintf("编码 %s 失败：%v", name, err)
			return res, nil
		}
		if err := config.WriteConfigJSON(config.ConfigDir(), name, rawJSON); err != nil {
			res.Message = fmt.Sprintf("写入 %s 失败：%v", name, err)
			return res, nil
		}
		// 回读校验：新磁盘内容必须与写入文档一致。
		readBack, err := config.ReadConfigJSON(config.ConfigDir(), name)
		if err != nil {
			res.Message = fmt.Sprintf("回读 %s 失败：%v", name, err)
			return res, nil
		}
		got, err := decodeHostJSON(readBack)
		if err != nil {
			res.Message = fmt.Sprintf("回读解析 %s 失败：%v", name, err)
			return res, nil
		}
		wantJSON, _ := json.Marshal(doc.newDoc)
		gotJSON, _ := json.Marshal(got)
		if !bytes.Equal(wantJSON, gotJSON) {
			res.Message = fmt.Sprintf("回读校验 %s 不一致，已保留备份 %s", name, backup)
			return res, nil
		}
		applied++
	}
	res.Applied = true
	res.Message = fmt.Sprintf("已应用 %d 项配置变更（备份位于 config/backups）", len(plan.changes))
	b.appendHostEvent(embedded.LevelInfo, "audit", "CONFIG_APPLIED", "deck/config",
		res.Message, map[string]any{"changes": len(plan.changes), "restart": plan.needsRestart}, false, "")
	for _, ch := range plan.changes {
		b.recordChange("config", ch.Path, fmt.Sprintf("%s: %s → %s", ch.Path, shorHostText(ch.OldText), shorHostText(ch.NewText)), "ok")
		if ch.Path == "general.system.pure_server_mode" {
			if enabled, ok := ch.NewValue.(bool); ok {
				applyRuntimePureServerMode(enabled)
			}
		}
	}
	_ = applied
	return res, nil
}

func shorHostText(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len([]rune(s)) > 28 {
		return string([]rune(s)[:28]) + "…"
	}
	return s
}

// ---- 本机桌面操作安全状态（不进入 SSE / 远端快照）----

// DesktopSecurity 实现 Astral Deck 的可选本机安全状态接口：
// 桌面操作密钥只在本机进程内读取，不经 deck/v1 网络契约广播。
func (b *HostDeckBackend) DesktopSecurity(ctx context.Context) (embedded.DesktopSecurity, error) {
	if b.closed {
		return embedded.DesktopSecurity{}, errors.New("宿主后端已关闭")
	}
	key := desktopaccess.Current()
	run := desktoporch.Snapshot()
	return embedded.DesktopSecurity{
		Available: true, Key: key.Key, Unlocked: key.Unlocked,
		Running: run.Running, Stopping: run.Stopping,
		Instruction: run.Instruction, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
		Result: run.Result, Error: run.Error,
	}, nil
}

func actionParamInt(params map[string]any, key string, def int) int {
	if params == nil {
		return def
	}
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i
		}
	}
	return def
}

func actionParamString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	v, ok := params[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// ---- 写操作 ----

func (b *HostDeckBackend) Action(ctx context.Context, req embedded.ActionRequest) (embedded.ActionResult, error) {
	if b.readOnly && req.Action != "export.cancel" {
		return embedded.ActionResult{}, errors.New("当前会话为只读模式")
	}
	switch req.Action {
	case "export.cancel":
		id := req.TargetID
		if id == "" && req.Params != nil {
			id, _ = req.Params["job_id"].(string)
		}
		if strings.TrimSpace(id) == "" {
			return embedded.ActionResult{OK: false, Message: "缺少导出任务 ID"}, nil
		}
		if err := b.exports.Cancel(id); err != nil {
			return embedded.ActionResult{OK: false, Message: err.Error()}, nil
		}
		b.appendHostEvent(embedded.LevelInfo, "audit", "EXPORT_CANCELLED", "deck/export",
			"已取消日志导出任务 "+id, nil, false, "")
		return embedded.ActionResult{OK: true, Message: "已取消导出任务 " + id}, nil
	case "model.load":
		id := strings.TrimSpace(req.TargetID)
		if id == "" {
			return embedded.ActionResult{OK: false, Message: "缺少模型 ID"}, nil
		}
		if err := runtime.TryLoad(id, 1500*time.Millisecond); err != nil {
			b.appendHostEvent(embedded.LevelWarn, "result", "MODEL_LOAD_FAILED", "deck/model",
				"装载模型 "+id+" 失败："+err.Error(), map[string]any{"model": id}, true, "模型装载失败")
			return embedded.ActionResult{OK: false, Message: "装载失败：" + err.Error()}, nil
		}
		b.auditAction("MODEL_LOADED", "已装载模型 "+id, map[string]any{"model": id})
		return embedded.ActionResult{OK: true, Message: "模型 " + id + " 已装载"}, nil
	case "model.unload":
		id := strings.TrimSpace(req.TargetID)
		if id == "" {
			return embedded.ActionResult{OK: false, Message: "缺少模型 ID"}, nil
		}
		unloaded, err := runtime.TryUnload(id, 1500*time.Millisecond)
		if err != nil {
			return embedded.ActionResult{OK: false, Message: "卸载失败：" + err.Error()}, nil
		}
		if !unloaded {
			return embedded.ActionResult{OK: true, Message: "模型 " + id + " 当前未装载"}, nil
		}
		b.auditAction("MODEL_UNLOADED", "已卸载模型 "+id, map[string]any{"model": id})
		return embedded.ActionResult{OK: true, Message: "模型 " + id + " 已卸载"}, nil
	case "kv.release":
		if err := b.releaseKVCaches(ctx); err != nil {
			return embedded.ActionResult{OK: false, Message: "释放 KV 失败：" + err.Error()}, nil
		}
		b.auditAction("KV_RELEASED", "已释放全部 KV 缓存凭据", nil)
		return embedded.ActionResult{OK: true, Message: "已释放全部 KV 快照"}, nil
	case "logs.clear":
		b.syncMu.Lock()
		b.syncTelemetryLogsLocked()
		removed, err := b.store.Clear()
		b.syncMu.Unlock()
		if err != nil {
			return embedded.ActionResult{OK: false, Message: "清空历史日志失败：" + err.Error()}, nil
		}
		return embedded.ActionResult{OK: true, Message: "已清空历史日志（" + strconv.Itoa(removed) + " 条）"}, nil
	case "run.cancel":
		roles := logbuf.InterruptModelInference()
		if len(roles) == 0 {
			return embedded.ActionResult{OK: false, Message: "当前没有进行中的模型推理"}, nil
		}
		b.auditAction("RUN_CANCELLED", "已中断进行中的模型推理："+strings.Join(roles, "、"),
			map[string]any{"roles": roles, "run_id": req.TargetID})
		return embedded.ActionResult{OK: true, Message: "已请求中断 " + strconv.Itoa(len(roles)) + " 个模型推理"}, nil
	case "run.retry":
		return embedded.ActionResult{OK: false, Message: "宿主运行重试由对话/生活链入口发起，控制台不直接重放"}, nil
	case "proxy.start":
		backendPort := actionParamInt(req.Params, "backend_port", 0)
		proxyPort := actionParamInt(req.Params, "proxy_port", 0)
		ip := actionParamString(req.Params, "ip")
		if err := b.startProxy(backendPort, proxyPort, ip, false); err != nil {
			return embedded.ActionResult{OK: false, Message: "启动 HTTPS 代理失败：" + err.Error()}, nil
		}
		info, _ := proxy.ActiveInfo()
		return embedded.ActionResult{OK: true, Message: "HTTPS 代理已启动：" + info.QRText}, nil
	case "proxy.stop":
		if err := b.stopProxy(); err != nil {
			return embedded.ActionResult{OK: false, Message: "停止 HTTPS 代理失败：" + err.Error()}, nil
		}
		return embedded.ActionResult{OK: true, Message: "HTTPS 代理已停止"}, nil
	case "desktop.unlock":
		key := actionParamString(req.Params, "key")
		if err := desktopaccess.Unlock(key); err != nil {
			return embedded.ActionResult{OK: false, Message: err.Error()}, nil
		}
		b.appendHostEvent(embedded.LevelInfo, "audit", "DESKTOP_UNLOCKED", "deck/security",
			"桌面操作已在本机解锁", nil, false, "")
		b.recordChange("security", "desktop-key", "桌面操作已解锁", "ok")
		return embedded.ActionResult{OK: true, Message: "桌面操作已解锁"}, nil
	case "desktop.lock":
		desktopaccess.Lock()
		b.appendHostEvent(embedded.LevelInfo, "audit", "DESKTOP_LOCKED", "deck/security",
			"桌面操作已重新锁定", nil, false, "")
		b.recordChange("security", "desktop-key", "桌面操作已锁定", "info")
		return embedded.ActionResult{OK: true, Message: "桌面操作已锁定"}, nil
	case "desktop.stop":
		if !desktoporch.Stop() {
			return embedded.ActionResult{OK: false, Message: "当前没有运行中的桌面操作"}, nil
		}
		b.appendHostEvent(embedded.LevelWarn, "audit", "DESKTOP_STOP_REQUESTED", "deck/security",
			"已请求中断桌面操作", nil, false, "")
		return embedded.ActionResult{OK: true, Message: "已请求中断桌面操作"}, nil
	case "window.open":
		id := strings.TrimSpace(req.TargetID)
		if id == "" {
			id = actionParamString(req.Params, "id")
		}
		if id == "" {
			id = WindowChat
		}
		if err := openFrontendSurface(id); err != nil {
			return embedded.ActionResult{OK: false, Message: "打开前端窗口失败：" + err.Error()}, nil
		}
		label := frontendWindowLabel(id)
		b.auditAction("WINDOW_OPENED", "已打开或置前前端窗口："+label, map[string]any{"window": id})
		return embedded.ActionResult{OK: true, Message: "已打开前端窗口：" + label + "（已打开时自动置前）"}, nil
	case "server.mode.toggle":
		enabled := !runmode.PureServerMode()
		if req.Params != nil {
			if raw, ok := req.Params["enabled"]; ok {
				if value, ok := raw.(bool); ok {
					enabled = value
				}
			}
		}
		message := ApplyPureServerMode(enabled)
		code := "PURE_SERVER_MODE_OFF"
		if enabled {
			code = "PURE_SERVER_MODE_ON"
		}
		b.auditAction(code, message, map[string]any{"enabled": enabled})
		return embedded.ActionResult{OK: true, Message: message}, nil
	default:
		return embedded.ActionResult{}, fmt.Errorf("不支持的操作：%s", req.Action)
	}
}

func (b *HostDeckBackend) auditAction(code, message string, attrs map[string]any) {
	b.appendHostEvent(embedded.LevelInfo, "audit", code, "deck/action", message, attrs, false, "")
	b.recordChange("config", code, message, "ok")
}

func (b *HostDeckBackend) releaseKVCaches(ctx context.Context) error {
	body := bytes.NewBufferString(`{"all":true}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://127.0.0.1:"+strconv.Itoa(config.BasicPort)+"/agent/kv/caches", body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (b *HostDeckBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()
	if b.cancel != nil {
		b.cancel()
	}
	b.wg.Wait()
	b.mu.Lock()
	owned := b.proxyOwned
	b.mu.Unlock()
	if owned {
		if err := b.stopProxy(); err != nil {
			logger.Warn("LunarHarness", "关闭 Astral Deck 时停止 HTTPS 代理失败: %v", err)
		}
	}
	if b.exports != nil {
		b.exports.Close()
	}
	if b.store != nil {
		return b.store.Close()
	}
	return nil
}
