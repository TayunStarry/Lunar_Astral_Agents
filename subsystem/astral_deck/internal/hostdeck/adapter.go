// Package hostdeck adapts a real Lunar Harness / Selenode runtime HTTP surface
// to the deck/v1 Backend boundary.
//
// The real runtime currently exposes model/slot status, KV cache inventory and
// model/KV control endpoints. Runs, steps, agents, effective configuration and
// host structured logs are not exposed there yet; the adapter reports those
// surfaces honestly as empty rather than inventing data.
package hostdeck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
	"LunarSubsystem/AstralDeck/internal/logcore"
)

const maxResponseBytes = 4 << 20

// Options configures the upstream adapter.
type Options struct {
	BaseURL          string
	Client           *http.Client
	ExportDir        string
	LogDir           string
	LogSegmentBytes  int64
	LogRetentionDays int
	LogMaxBytes      int64
	ReadOnly         bool
	Now              func() time.Time
}

type slotRow struct {
	Slot     string `json:"slot"`
	Model    string `json:"model"`
	Loaded   bool   `json:"loaded"`
	LoadedAt string `json:"loaded_at,omitempty"`
	LastUsed string `json:"last_used,omitempty"`
}

type modelRow struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Slot    string `json:"slot"`
	Backend string `json:"backend"`
	Model   string `json:"model"`
}

type statusResponse struct {
	Enabled      bool            `json:"enabled"`
	ImageEnabled bool            `json:"image_enabled"`
	Backend      json.RawMessage `json:"backend"`
	Slots        []slotRow       `json:"slots"`
}

type modelsResponse struct {
	Data  []modelRow `json:"data"`
	Slots []slotRow  `json:"slots"`
}

type kvEntry struct {
	ID            string `json:"id"`
	CoveredTokens int    `json:"covered_tokens"`
	Messages      int    `json:"messages"`
	Hits          int    `json:"hits"`
	UpdatedAt     string `json:"updated_at"`
}

type kvResponse struct {
	MaxEntries int       `json:"max_entries"`
	TTLSeconds int       `json:"ttl_seconds"`
	Entries    []kvEntry `json:"entries"`
}

// Adapter polls the real runtime and owns the adapter-side log store/export
// manager used for control audit records.
type Adapter struct {
	base       string
	client     *http.Client
	now        func() time.Time
	readOnly   bool
	persistErr string
	started    time.Time

	store   *logcore.Store
	exports *logcore.ExportManager

	mu          sync.Mutex
	revision    uint64
	outage      bool
	everOnline  bool
	lastStatus  *contract.Snapshot
	lastTasks   []contract.Change
	lastActions []contract.Change
	closed      bool
}

// New builds an adapter for the given runtime upstream URL.
func New(opts Options) *Adapter {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:18764"
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 6 * time.Second}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	dir := strings.TrimSpace(opts.ExportDir)
	if dir == "" {
		dir = "local_data/exports"
	}
	store := logcore.NewStore()
	persistErr := ""
	if strings.TrimSpace(opts.LogDir) != "" {
		ps, err := logcore.NewPersistentStore(logcore.PersistOptions{
			Dir:           opts.LogDir,
			SegmentBytes:  opts.LogSegmentBytes,
			RetentionDays: opts.LogRetentionDays,
			MaxBytes:      opts.LogMaxBytes,
			Now:           now,
		})
		if err != nil {
			persistErr = err.Error()
		} else {
			store = ps
		}
	}
	a := &Adapter{
		base:       base,
		client:     client,
		now:        now,
		readOnly:   opts.ReadOnly,
		persistErr: persistErr,
		started:    now(),
		store:      store,
	}
	a.exports = logcore.NewExportManager(a.store, dir, func() *contract.Snapshot {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.lastStatus == nil {
			return nil
		}
		cp := *a.lastStatus
		return &cp
	})
	if persistErr != "" {
		a.appendLog(contract.LevelError, "error", "LOG_PERSIST_FAILED", "日志持久化初始化失败，已降级为内存日志："+persistErr, "", true, "日志落盘失败")
	}
	a.appendLog(contract.LevelInfo, "state", "HOST_ADAPTER_READY", "宿主上游适配器已启动："+base+"（推理槽位 / 模型 / KV 观测与模型控制）", "", false, "")
	return a
}

func (a *Adapter) appendLog(level, kind, code, message, modelID string, important bool, reason string) {
	a.store.Append(contract.LogEvent{
		Level:           level,
		Kind:            kind,
		Code:            code,
		Component:       "deck/host",
		Message:         message,
		ModelID:         modelID,
		Important:       important,
		ImportantReason: reason,
		Attrs:           map[string]any{"upstream": a.base},
		Outcome:         outcomeFor(level),
	})
}

func outcomeFor(level string) string {
	switch level {
	case contract.LevelError, contract.LevelFatal:
		return "error"
	case contract.LevelWarn:
		return "degraded"
	default:
		return "ok"
	}
}

func (a *Adapter) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		return err
	}
	return a.doJSON(req, out)
}

func (a *Adapter) postJSON(ctx context.Context, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return a.doJSON(req, out)
}

func (a *Adapter) doJSON(req *http.Request, out any) error {
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("连接宿主上游失败 (%s): %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("读取宿主上游响应失败 (%s): %w", req.URL.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := upstreamErrorText(body)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		if msg == "" {
			msg = resp.Status
		}
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return fmt.Errorf("宿主上游返回 %d (%s): %s", resp.StatusCode, req.URL.Path, msg)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("解析宿主上游响应失败 (%s): %w", req.URL.Path, err)
	}
	return nil
}

func upstreamErrorText(body []byte) string {
	var payload struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	if payload.Message != "" {
		return payload.Message
	}
	switch v := payload.Error.(type) {
	case string:
		return v
	case map[string]any:
		if m, ok := v["message"].(string); ok {
			return m
		}
	}
	return ""
}

func (a *Adapter) noteFailure(err error) {
	a.mu.Lock()
	first := !a.outage
	a.outage = true
	a.mu.Unlock()
	if first {
		a.appendLog(contract.LevelError, "error", "HOST_UPSTREAM_UNREACHABLE", "宿主上游不可达："+err.Error(), "", true, "上游连接中断")
	}
}

func (a *Adapter) noteOnline() {
	a.mu.Lock()
	recovered := a.everOnline && a.outage
	a.outage = false
	a.everOnline = true
	a.mu.Unlock()
	if recovered {
		a.appendLog(contract.LevelInfo, "state", "HOST_UPSTREAM_RECOVERED", "宿主上游连接已恢复："+a.base, "", true, "上游恢复")
	}
}

// Snapshot aggregates real runtime status, model/slot rows and KV inventory.
func (a *Adapter) Snapshot(ctx context.Context) (contract.Snapshot, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return contract.Snapshot{}, errors.New("宿主上游适配器已关闭")
	}
	a.mu.Unlock()

	var st statusResponse
	if err := a.getJSON(ctx, "/agent/status", &st); err != nil {
		a.noteFailure(err)
		return contract.Snapshot{}, err
	}
	var models modelsResponse
	if err := a.getJSON(ctx, "/agent/models", &models); err != nil {
		a.noteFailure(err)
		return contract.Snapshot{}, err
	}
	var kv kvResponse
	if err := a.getJSON(ctx, "/agent/kv/caches", &kv); err != nil {
		a.noteFailure(err)
		return contract.Snapshot{}, err
	}
	a.noteOnline()

	slots := st.Slots
	if len(slots) == 0 {
		slots = models.Slots
	}
	modelSlots := mapModels(models.Data, slots)
	metrics := parseBackendMetrics(st.Backend)
	kvSummary := summarizeKV(kv)

	now := a.now()
	a.mu.Lock()
	a.revision++
	rev := a.revision
	a.mu.Unlock()

	note := "真实宿主上游 " + a.base + "：仅暴露推理槽位 / 模型 / KV；运行、步骤、智能体、配置与宿主结构化日志等待宿主扩展"
	if !st.Enabled {
		note = "宿主推理引擎未启用：" + a.base
	}
	if !st.ImageEnabled {
		note += "；图像引擎未启用"
	}
	storage := a.logStorageStatus()
	if storage.Persistence == "disk" {
		note += " · 适配器日志落盘：" + storage.Dir
		if storage.LastError != "" {
			note += "（落盘异常：" + storage.LastError + "）"
		}
	} else {
		note += " · 适配器日志仅在内存"
	}
	snap := contract.Snapshot{
		Schema:      contract.SchemaVersion,
		Revision:    rev,
		Seq:         a.store.LatestSeq(),
		GeneratedAt: now,
		Capabilities: contract.Capabilities{
			Observe: true,
			Operate: !a.readOnly,
			Admin:   false,
		},
		Health: contract.ServiceHealth{
			Online:        true,
			Version:       "selenode-runtime",
			UptimeSeconds: int64(now.Sub(a.started).Seconds()),
			Endpoint:      a.base,
			LAN:           false,
			StartedAt:     a.started,
			Note:          note,
		},
		Metrics:    metrics,
		Runs:       []contract.Run{},
		Models:     modelSlots,
		KV:         kvSummary,
		Changes:    []contract.Change{},
		Agents:     []contract.AgentState{},
		Config:     []contract.ConfigEntry{},
		LogStorage: storage,
	}
	a.mu.Lock()
	a.lastStatus = &snap
	a.mu.Unlock()
	return snap, nil
}

func mapModels(rows []modelRow, slots []slotRow) []contract.ModelSlot {
	byID := make(map[string]modelRow, len(rows))
	bySlot := make(map[string][]modelRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
		bySlot[row.Slot] = append(bySlot[row.Slot], row)
	}
	out := make([]contract.ModelSlot, 0, len(slots))
	seen := map[string]bool{}
	for _, sl := range slots {
		if sl.Slot == "" {
			continue
		}
		seen[sl.Slot] = true
		row, ok := byID[sl.Model]
		if !ok {
			if candidates := bySlot[sl.Slot]; len(candidates) > 0 {
				row = candidates[0]
			}
		}
		modelID := sl.Model
		if modelID == "" {
			modelID = row.ID
		}
		entry := contract.ModelSlot{
			Slot:  sl.Slot,
			Model: modelID,
			Kind:  row.Kind,
			State: "idle",
		}
		if sl.Loaded {
			entry.State = "loaded"
		}
		if row.Backend != "" {
			entry.Sampling = "后端 " + row.Backend
		}
		if row.Backend == "cpu" {
			entry.CPUOnly = true
		}
		entry.File = row.Model
		entry.LastUsed = parseTime(sl.LastUsed)
		if entry.LastUsed.IsZero() {
			entry.LastUsed = parseTime(sl.LoadedAt)
		}
		if sl.Model == "" && !sl.Loaded {
			if len(bySlot[sl.Slot]) > 1 {
				entry.Note = "槽位空闲，已配置多个候选模型；装载时指定具体模型 ID"
			} else if len(bySlot[sl.Slot]) == 0 {
				entry.Note = "槽位空闲，未配置对应模型"
			}
		}
		if entry.Kind == "" {
			entry.Kind = kindForSlot(sl.Slot)
		}
		out = append(out, entry)
	}
	// Configured models whose slot was not reported still deserve a row.
	var extras []contract.ModelSlot
	seenExtra := map[string]bool{}
	for _, row := range rows {
		if row.Slot == "" || seen[row.Slot] || seenExtra[row.Slot] {
			continue
		}
		seenExtra[row.Slot] = true
		extras = append(extras, contract.ModelSlot{
			Slot:     row.Slot,
			Model:    row.ID,
			Kind:     row.Kind,
			State:    "idle",
			Sampling: "后端 " + row.Backend,
			File:     row.Model,
			CPUOnly:  row.Backend == "cpu",
			Note:     "上游未返回该槽位状态",
		})
	}
	out = append(out, extras...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

func kindForSlot(slot string) string {
	switch {
	case strings.Contains(slot, "tts") || strings.Contains(slot, "align"):
		return "tts"
	case strings.Contains(slot, "tool"):
		return "tool"
	case strings.Contains(slot, "gpu") || strings.Contains(slot, "generate"):
		return "chat"
	default:
		return ""
	}
}

func parseBackendMetrics(raw json.RawMessage) contract.Metrics {
	if len(raw) == 0 || string(raw) == "null" {
		return contract.Metrics{}
	}
	var info struct {
		Selected string `json:"selected"`
		GPU      bool   `json:"gpu"`
		CUDA     struct {
			Devices []struct {
				Name           string `json:"name"`
				MemoryFreeMiB  int    `json:"memory_free_mib"`
				MemoryTotalMiB int    `json:"memory_total_mib"`
			} `json:"devices"`
		} `json:"cuda"`
	}
	if json.Unmarshal(raw, &info) != nil || !info.GPU || len(info.CUDA.Devices) == 0 {
		return contract.Metrics{}
	}
	dev := info.CUDA.Devices[0]
	total := dev.MemoryTotalMiB
	used := total - dev.MemoryFreeMiB
	if used < 0 {
		used = 0
	}
	return contract.Metrics{GPUUsedMiB: used, GPUTotalMiB: total}
}

func summarizeKV(kv kvResponse) contract.KVSummary {
	sum := contract.KVSummary{Entries: len(kv.Entries)}
	if len(kv.Entries) > 0 {
		sum.Owners = []contract.KVOwner{{Name: "上游 KV 句柄", Count: len(kv.Entries)}}
	}
	return sum
}

func parseTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (a *Adapter) logStorageStatus() *contract.LogStorageStatus {
	info := a.store.Persistence()
	st := &contract.LogStorageStatus{
		Persistence:     "memory",
		Dir:             info.Dir,
		Segments:        info.Segments,
		Bytes:           info.Bytes,
		MaxBytes:        info.MaxBytes,
		RetentionDays:   info.RetentionDays,
		DroppedSegments: info.DroppedSegments,
		DroppedEvents:   info.DroppedEvents,
		CorruptLines:    info.CorruptLines,
		LastError:       info.LastError,
	}
	if info.Enabled {
		st.Persistence = "disk"
	}
	return st
}

func (a *Adapter) LatestSeq(ctx context.Context) (uint64, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return 0, errors.New("宿主上游适配器已关闭")
	}
	return a.store.LatestSeq(), nil
}

func (a *Adapter) QueryLogs(ctx context.Context, q contract.LogQuery) (contract.LogQueryResult, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return contract.LogQueryResult{}, errors.New("宿主上游适配器已关闭")
	}
	return a.store.Query(q), nil
}

func (a *Adapter) StartExport(ctx context.Context, spec contract.ExportSpec) (contract.ExportJob, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return contract.ExportJob{}, errors.New("宿主上游适配器已关闭")
	}
	return a.exports.Start(ctx, spec)
}

func (a *Adapter) ListExports(ctx context.Context) ([]contract.ExportJob, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, errors.New("宿主上游适配器已关闭")
	}
	return a.exports.List(), nil
}

func (a *Adapter) CancelExport(ctx context.Context, id string) error {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return errors.New("宿主上游适配器已关闭")
	}
	return a.exports.Cancel(id)
}

func (a *Adapter) PreviewConfig(ctx context.Context, drafts map[string]any) (contract.ConfigPreview, error) {
	return contract.ConfigPreview{
		Valid:  false,
		Errors: []string{"真实宿主适配器暂未接入配置写服务：宿主配置由 /config/read 与 /config/write 管理，待后续映射到 deck/v1 配置来源链"},
	}, nil
}

func (a *Adapter) ApplyConfig(ctx context.Context, drafts map[string]any) (contract.ConfigApplyResult, error) {
	return contract.ConfigApplyResult{
		Applied: false,
		Preview: contract.ConfigPreview{Valid: false, Errors: []string{"真实宿主适配器暂未接入配置写服务"}},
		Message: "未应用任何更改：真实宿主适配器当前只读配置面",
	}, nil
}

// Action forwards model load/unload and KV release to the real runtime.
func (a *Adapter) Action(ctx context.Context, req contract.ActionRequest) (contract.ActionResult, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return contract.ActionResult{}, errors.New("宿主上游适配器已关闭")
	}
	switch req.Action {
	case "export.cancel":
		if err := a.exports.Cancel(req.TargetID); err != nil {
			return contract.ActionResult{OK: false, Message: err.Error()}, nil
		}
		return contract.ActionResult{OK: true, Message: "已请求取消导出任务 " + req.TargetID}, nil
	case "logs.clear":
		if a.readOnly {
			return contract.ActionResult{OK: false, Message: "当前为只读模式，已拒绝写操作"}, nil
		}
		removed, err := a.store.Clear()
		if err != nil {
			return contract.ActionResult{OK: false, Message: "清空历史日志失败：" + err.Error()}, nil
		}
		return contract.ActionResult{OK: true, Message: fmt.Sprintf("已清空历史日志（%d 条）", removed)}, nil
	case "model.load", "model.unload", "kv.release":
		if a.readOnly {
			return contract.ActionResult{OK: false, Message: "当前为只读模式，已拒绝写操作"}, nil
		}
	default:
		return contract.ActionResult{OK: false, Message: "真实宿主适配器不支持操作：" + req.Action + "（运行与智能体控制尚未由宿主暴露）"}, nil
	}

	target := strings.TrimSpace(req.TargetID)
	switch req.Action {
	case "model.load", "model.unload":
		if target == "" {
			return contract.ActionResult{OK: false, Message: "缺少模型 ID"}, nil
		}
		path := "/agent/models/" + strings.TrimPrefix(req.Action, "model.")
		var out struct {
			Model    string `json:"model"`
			Loaded   bool   `json:"loaded"`
			Unloaded bool   `json:"unloaded"`
		}
		if err := a.postJSON(ctx, path, map[string]string{"model": target}, &out); err != nil {
			a.appendLog(contract.LevelError, "error", "HOST_MODEL_ACTION_FAILED", err.Error(), target, true, "模型控制失败")
			return contract.ActionResult{OK: false, Message: err.Error()}, nil
		}
		verb := "装载"
		if req.Action == "model.unload" {
			verb = "卸载"
		}
		msg := fmt.Sprintf("已向宿主提交模型%s请求：%s", verb, target)
		if req.Action == "model.load" && out.Loaded {
			msg += "（已就绪）"
		}
		if req.Action == "model.unload" && out.Unloaded {
			msg += "（已卸载）"
		}
		a.appendLog(contract.LevelInfo, "audit", "HOST_MODEL_ACTION", msg, target, true, "模型"+verb)
		return contract.ActionResult{OK: true, Message: msg}, nil
	case "kv.release":
		var out struct {
			Released any `json:"released"`
		}
		if err := a.postJSON(ctx, "/agent/kv/caches", map[string]any{"all": true}, &out); err != nil {
			a.appendLog(contract.LevelError, "error", "HOST_KV_RELEASE_FAILED", err.Error(), "", true, "KV 释放失败")
			return contract.ActionResult{OK: false, Message: err.Error()}, nil
		}
		msg := "已请求宿主释放全部 KV 快照"
		a.appendLog(contract.LevelInfo, "audit", "HOST_KV_RELEASE", msg, "", true, "释放 KV 快照")
		return contract.ActionResult{OK: true, Message: msg}, nil
	}
	return contract.ActionResult{OK: false, Message: "未知操作"}, nil
}

func (a *Adapter) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.mu.Unlock()
	a.exports.Close()
	return a.store.Close()
}
