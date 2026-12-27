package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
	"LunarSubsystem/AstralDeck/internal/logcore"
)

type DemoOptions struct {
	ExportDir        string
	StateDir         string
	ReadOnly         bool
	Now              func() time.Time
	LogDir           string
	LogSegmentBytes  int64
	LogRetentionDays int
	LogMaxBytes      int64
}

// Demo is a stateful, self-contained runtime simulator used by `astral --demo`
// and the local demo gateway. It speaks exactly the same deck/v1 contract as
// a live backend.
type Demo struct {
	mu             sync.Mutex
	nowFn          func() time.Time
	startedAt      time.Time
	store          *logcore.Store
	exports        *logcore.ExportManager
	stateDir       string
	caps           contract.Capabilities
	runs           []contract.Run
	models         []contract.ModelSlot
	kv             contract.KVSummary
	agents         []contract.AgentState
	config         []contract.ConfigEntry
	metrics        contract.Metrics
	network        contract.NetworkStatus
	desktop        contract.DesktopSecurity
	traces         []contract.TurnTrace
	traceMeta      contract.TraceSummary
	tasks          []contract.TaskProgress
	changes        []contract.Change
	healthNote     string
	persistErr     string
	revision       uint64
	nextRunID      int
	pureServerMode bool
	lastTick       time.Time
	accumMs        int64
	tickCount      int
	cycle          int
	closed         bool
}

func NewDemo(opts DemoOptions) *Demo {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	exportDir := opts.ExportDir
	if exportDir == "" {
		exportDir = DefaultExportDir()
	}
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = filepath.Join(exportDir, ".astral-state")
	}
	store := logcore.NewStore()
	persistErr := ""
	if strings.TrimSpace(opts.LogDir) != "" {
		ps, err := logcore.NewPersistentStore(logcore.PersistOptions{
			Dir:           opts.LogDir,
			SegmentBytes:  opts.LogSegmentBytes,
			RetentionDays: opts.LogRetentionDays,
			MaxBytes:      opts.LogMaxBytes,
			Now:           nowFn,
		})
		if err != nil {
			persistErr = err.Error()
		} else {
			store = ps
		}
	}
	d := &Demo{
		nowFn:      nowFn,
		startedAt:  now.Add(-2*time.Hour - 14*time.Minute),
		store:      store,
		stateDir:   stateDir,
		persistErr: persistErr,
		caps: contract.Capabilities{
			Observe: true,
			Operate: !opts.ReadOnly,
			Admin:   !opts.ReadOnly,
		},
		nextRunID: 1283,
		lastTick:  now,
	}
	d.initState(now)
	if persistErr != "" {
		d.store.Append(contract.LogEvent{
			Level: contract.LevelError, Kind: "error", Code: "LOG_PERSIST_FAILED", Component: "logcore/disk",
			Message: "日志持久化初始化失败，已降级为内存日志：" + persistErr, Outcome: "degraded",
			Important: true, ImportantReason: "日志落盘失败",
		})
	}
	d.exports = logcore.NewExportManager(d.store, exportDir, func() *contract.Snapshot {
		s, err := d.Snapshot(context.Background())
		if err != nil {
			return nil
		}
		return &s
	})
	return d
}

func (d *Demo) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	exp := d.exports
	d.mu.Unlock()
	if exp != nil {
		exp.Close()
	}
	return d.store.Close()
}

func (d *Demo) initState(now time.Time) {
	d.healthNote = "本地演示数据源 · 不连接真实服务"
	d.network = contract.NetworkStatus{Proxy: contract.ProxyStatus{
		Running: true, BackendPort: 36789, ProxyPort: 36794, IP: "192.168.1.20",
		URL: "https://192.168.1.20:36794", ActiveConnections: 2,
		DefaultBackendPort: 36789, DefaultProxyPort: 36794, DefaultIP: "192.168.1.20",
		LocalIPs: []string{"192.168.1.20", "10.0.0.18", "127.0.0.1"}, AllowLAN: true,
	}}
	d.desktop = contract.DesktopSecurity{
		Available: true, Key: "7f3a9c2e51b84d60a7e2c9f41b3d8e62c5a70f19d4b8e3a6c2f1d9b7e4508a3c",
		Unlocked: false,
	}
	d.metrics = contract.Metrics{
		GPUUsedMiB: 15100, GPUTotalMiB: 16384,
		RAMUsedMiB: 21400, RAMTotalMiB: 32768,
		CPUPercent: 18, TokensPerSec: 63.2, TTFTMs: 410, P95Ms: 4800,
		KVHitRate: .81, ErrorRate: .013, WindowErrors: 3,
		Throughput: []float64{42, 48, 51, 49, 57, 63, 60, 58, 62, 66, 64, 61, 60, 58, 63, 67, 69, 66, 62, 59, 61, 64, 63, 63.2},
	}
	d.tasks = []contract.TaskProgress{
		{Key: "image:demo-paint-1", Kind: "paint", Label: "雨夜旧书店的橱窗插画", Stage: "扩散生成", Percent: 63, Status: "running", StartedAt: now.Add(-42 * time.Second), UpdatedAt: now.Add(-1 * time.Second)},
		{Key: "music:demo-music-1", Kind: "music", Label: "星港夜曲", Stage: "音色渲染 DiT", Percent: 78, Status: "running", StartedAt: now.Add(-96 * time.Second), UpdatedAt: now.Add(-2 * time.Second)},
		{Key: "creation:demo-create-1", Kind: "creation", Label: "task_042", Stage: "故事写作", Percent: 42, Status: "failed", Error: "模型响应超时，已保留大纲与已完成章节", StartedAt: now.Add(-6 * time.Minute), UpdatedAt: now.Add(-50 * time.Second)},
	}
	d.models = []contract.ModelSlot{
		{Slot: "primary", Model: "qwen-4", Kind: "vlm", State: "loaded", VRAMMiB: 12083, ContextUsed: 12400, ContextMax: 32768, TokensPerSec: 63.2, TTFTMs: 410, LastUsed: now.Add(-2 * time.Second), Quant: "Q4_K_M", File: "local_data/models/text-generation/Qwen4-35B-A3B-UD-Q4_K_M-00001-of-00002.gguf", Sampling: "temp 0.75 · top_p 0.95 · ctx 32768"},
		{Slot: "image", Model: "qwen-image-2.1", Kind: "image", State: "idle", Quant: "Q4_K_M", File: "local_data/models/image-generation/qwen-image-2.1-Q4_K_M.gguf", Sampling: "steps 40 · cfg 1.0 · euler", Note: "按需装载 · 最大显存 10 GiB"},
		{Slot: "tts", Model: "qwen-tts-3", Kind: "tts", State: "loaded", VRAMMiB: 1434, TokensPerSec: 12.0, LastUsed: now.Add(-8 * time.Minute), Quant: "Q8_0", File: "local_data/models/voice-generation/Qwen3-tts-0.6b-q8_0.gguf", Sampling: "language zh · threads 8"},
		{Slot: "tool", Model: "priori-routing-tool", Kind: "tool", State: "loaded", VRAMMiB: 512, LastUsed: now.Add(-40 * time.Second), Quant: "Q8_0", CPUOnly: true, Note: "CPU 工具槽位 · 嵌入 / ASR / 路由"},
	}
	d.kv = contract.KVSummary{
		RAMUsedMiB: 2458, RAMTotalMiB: 4096, SSDUsedMiB: 2150, SSDTotalMiB: 8192,
		Entries: 18, HitRate: .81, ReadPerMin: 1200, WritePerMin: 140,
		Owners: []contract.KVOwner{{Name: "对话", Count: 6}, {Name: "记忆", Count: 4}, {Name: "工具", Count: 3}, {Name: "其他", Count: 5}},
	}

	activeSteps := d.templateSteps("1282", "dialogue", "月华", false)
	for i := range activeSteps {
		switch {
		case i < 3:
			activeSteps[i].Status = "done"
			activeSteps[i].Start = now.Add(-time.Duration(6900-int64(i)*1400) * time.Millisecond)
			activeSteps[i].DurationMs = int64(380 + i*520)
		case i == 3:
			activeSteps[i].Status = "running"
			activeSteps[i].Start = now.Add(-2100 * time.Millisecond)
			activeSteps[i].DurationMs = 2100
		default:
			activeSteps[i].Status = "queued"
		}
	}
	active := contract.Run{
		ID: "1282", Title: "月华·对话", Kind: "dialogue", Agent: "月华", Status: "running",
		StartedAt: now.Add(-6900 * time.Millisecond), DurationMs: 6900, CurrentStep: 4, TotalSteps: len(activeSteps),
		Trigger: "桌面端对话请求", CanCancel: true, Steps: activeSteps,
		LastEvidence: "read_file 已读取 8192 字节 · 进度 66%",
	}
	queuedSteps := d.templateSteps("1281", "memory", "记忆整理", true)
	queued := contract.Run{
		ID: "1281", Title: "记忆整理", Kind: "memory", Agent: "记忆整理", Status: "queued",
		StartedAt: now, CurrentStep: 0, TotalSteps: len(queuedSteps), QueueReason: "等待 primary 槽位",
		Trigger: "记忆轮转", CanCancel: true, Steps: queuedSteps,
	}
	doneSteps := d.templateSteps("1279", "image", "图像生成", false)
	for i := range doneSteps {
		doneSteps[i].Status = "done"
		doneSteps[i].DurationMs = int64(4000 + i*3200)
	}
	done := contract.Run{
		ID: "1279", Title: "图像生成 · 星港", Kind: "image", Agent: "图像生成", Status: "done",
		StartedAt: now.Add(-2 * time.Minute), FinishedAt: now.Add(-80 * time.Second), DurationMs: 40000,
		CurrentStep: len(doneSteps), TotalSteps: len(doneSteps), Trigger: "资源库创作任务", Steps: doneSteps,
	}
	failedSteps := d.templateSteps("1278", "search", "网页搜索", false)
	for i := range failedSteps {
		if i < 2 {
			failedSteps[i].Status = "done"
			failedSteps[i].DurationMs = 800
		} else if i == 2 {
			failedSteps[i].Status = "failed"
			failedSteps[i].DurationMs = 3200
			failedSteps[i].Error = "工具返回超时"
			failedSteps[i].Summary = "timeout after 3.2s"
		} else {
			failedSteps[i].Status = "skipped"
		}
	}
	failed := contract.Run{
		ID: "1278", Title: "网页搜索 · 新闻摘要", Kind: "search", Agent: "网页搜索", Status: "failed",
		StartedAt: now.Add(-150 * time.Second), FinishedAt: now.Add(-135 * time.Second), DurationMs: 15000,
		CurrentStep: 3, TotalSteps: len(failedSteps), Error: "工具返回超时", Trigger: "定时检索",
		CanRetry: true, Steps: failedSteps,
	}
	d.runs = []contract.Run{active, queued, failed, done}

	d.agents = []contract.AgentState{
		{Name: "月华", Kind: "persona", Status: "running", Model: "qwen-4", ContextUsed: 12400, ContextMax: 32768, ContextPct: 37.8, LastActive: now.Add(-time.Second), CurrentRunID: "1282", CurrentStep: 4, CurrentTotal: 7, ToolCount: 3, LastTool: "read_file", LastToolOK: true, LastToolMs: 1800, MemoryWrites: 3, MemoryLastAt: now.Add(-14 * time.Minute), Description: "主对话人格 · 月华", MemorySummary: "最近记忆：偏好使用中文、关注星港项目、习惯短句回复。"},
		{Name: "琉璃", Kind: "persona", Status: "idle", Model: "qwen-4", ContextUsed: 3800, ContextMax: 32768, ContextPct: 11.6, LastActive: now.Add(-6 * time.Minute), ToolCount: 4, MemoryWrites: 2, MemoryLastAt: now.Add(-42 * time.Minute), Description: "辅助对话人格 · 琉璃", MemorySummary: "最近记忆：负责整理与检索，偏好结构化输出。"},
		{Name: "记忆整理", Kind: "background", Status: "waiting", Model: "qwen-4", ContextUsed: 6800, ContextMax: 32768, ContextPct: 20.8, LastActive: now.Add(-2 * time.Second), CurrentRunID: "1281", CurrentStep: 0, CurrentTotal: 5, ToolCount: 2, MemoryWrites: 8, MemoryLastAt: now.Add(-9 * time.Minute), Description: "后台记忆归纳与轮转", MemorySummary: "待写入：本轮对话摘要与偏好更新。"},
		{Name: "网页搜索", Kind: "tool", Status: "error", Model: "gemma-4-12b", LastActive: now.Add(-135 * time.Second), ToolCount: 5, Error: "模型装载失败：显存不足", Description: "互联网检索与摘要"},
		{Name: "图像生成", Kind: "tool", Status: "idle", Model: "qwen-image-2.1", LastActive: now.Add(-80 * time.Second), ToolCount: 3, Description: "图像生成工作流"},
		{Name: "桌面助手", Kind: "tool", Status: "disabled", LastActive: now.Add(-2 * time.Hour), Description: "桌面感知与执行（当前停用）"},
	}
	d.config = defaultConfig()

	d.changes = []contract.Change{
		{Time: now.Add(-70 * time.Second), Kind: "model", Target: "qwen-4", Text: "qwen-4 装载成功 4.2s", Tone: "ok"},
		{Time: now.Add(-60 * time.Second), Kind: "config", Target: "general.yaml", Text: "配置已应用 · 2 项热更新", Tone: "neutral"},
		{Time: now.Add(-52 * time.Second), Kind: "export", Target: "jsonl", Text: "导出失败：目标目录不可写", Tone: "error"},
		{Time: now.Add(-35 * time.Second), Kind: "kv", Target: "qwen-4", Text: "KV 快照命中 2,400 tok", Tone: "neutral"},
	}
	d.traces = []contract.TurnTrace{
		{
			ID: "turn-1", Role: "月华", Model: "qwen-4", Phase: "等待工具", Active: true,
			StartedAt: now.Add(-6900 * time.Millisecond), DurationMs: 6900,
			Thinking: "用户想让我确认星港插画文件的当前状态，并检查输出目录里是否已有成品。\n先读一下 output/星港/notes.md，再决定是否需要重新生成画面。\n需要注意：读取路径必须使用工作区相对路径，避免越界。",
			Content:  "我先检查星港项目的说明文件和上次生成记录。",
			Tools: []contract.ToolCallTrace{
				{Name: "read_file", Args: `{"path":"output/星港/notes.md"}`, Result: "已生效 · read_file：读取 8192 字节，共 184 行", State: "done", At: now.Add(-5200 * time.Millisecond)},
				{Name: "list_dir", Args: `{"path":"output/星港"}`, Result: "执行中，等待工具返回…", State: "running", At: now.Add(-1800 * time.Millisecond)},
			},
		},
		{
			ID: "turn-2", Role: "记忆整理", Model: "qwen-4", Phase: "已结束", Active: false,
			StartedAt: now.Add(-95 * time.Second), FinishedAt: now.Add(-91 * time.Second), DurationMs: 4000,
			Thinking: "检查最近 24 小时的对话记忆，找出重复的偏好条目并合并。",
			Content:  "已将 8 条重复记忆合并为 1 条长期偏好，其余条目保留。",
		},
		{
			ID: "turn-3", Role: "图像生成", Model: "qwen-image-2.1", Phase: "已结束", Active: false,
			StartedAt: now.Add(-120 * time.Second), FinishedAt: now.Add(-80 * time.Second), DurationMs: 40000,
			Thinking: "根据星港主题组织画面：前景平台、中景船坞、远景巨型结构，保持 16:9 构图。",
			Content:  "生成完成：output/星港/cover.png（2048×1152）。",
			Tools: []contract.ToolCallTrace{
				{Name: "generate_image", Args: `{"prompt":"太空星港","ratio":"16:9"}`, Result: "已生效 · generate_image：输出 cover.png", State: "done", At: now.Add(-85 * time.Second)},
			},
		},
	}
	d.traceMeta = contract.TraceSummary{
		HistoryCap: 120, HistoryLen: len(d.traces), Created: len(d.traces),
		TextCap: 48 * 1024, Available: true,
	}
	if d.store.Count() == 0 {
		d.seedLogs(now)
	}
}

func (d *Demo) defaultHealth(now time.Time) contract.ServiceHealth {
	note := d.healthNote
	info := d.store.Persistence()
	if info.Enabled {
		note += fmt.Sprintf(" · 日志落盘 %s（%d 段，保留 %d 天 / 上限 %d MiB）", info.Dir, info.Segments, info.RetentionDays, info.MaxBytes>>20)
		if info.LastError != "" {
			note += " · 落盘异常：" + info.LastError
		}
	} else {
		note += " · 日志仅在内存（未指定 --log-dir）"
	}
	return contract.ServiceHealth{
		Online: true, Version: "astral-demo 0.1.0", UptimeSeconds: int64(now.Sub(d.startedAt).Seconds()),
		Endpoint: "127.0.0.1:18764", LAN: false, StartedAt: d.startedAt, Note: note, Demo: true,
	}
}

func (d *Demo) logStorageStatus() *contract.LogStorageStatus {
	info := d.store.Persistence()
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

func (d *Demo) seedLogs(now time.Time) {
	at := func(offset time.Duration) time.Time { return now.Add(-offset) }
	payload := "stack trace:\n  at tool.RESOLVE_PATH (tool/read_file.go:184)\n  at step.EXECUTE (chain/step.go:92)\n  at run.EXECUTE (chain/run.go:41)\n  path=output/missing/notes.md"
	events := []contract.LogEvent{
		{Timestamp: at(80 * time.Second), Level: contract.LevelError, Kind: "error", Code: "MODEL_LOAD_FAILED", Component: "runtime/model", ModelID: "gemma-4-12b", Message: "模型装载失败：显存不足（需要 8.4 GiB，可用 3.1 GiB）", Outcome: "failed", Important: true, ImportantReason: "模型装载失败", Attrs: map[string]any{"required_mib": 8602, "available_mib": 3174}},
		{Timestamp: at(70 * time.Second), Level: contract.LevelInfo, Kind: "state", Code: "MODEL_LOAD_DONE", Component: "runtime/model", ModelID: "qwen-4", Message: "qwen-4 装载成功，耗时 4.2s", DurationMs: 4200, Outcome: "ok", Important: true, ImportantReason: "模型装载", Attrs: map[string]any{"slot": "primary", "vram_mib": 12083, "ctx": 32768}},
		{Timestamp: at(65 * time.Second), Level: contract.LevelWarn, Kind: "state", Code: "CONFIG_RESTART_REQUIRED", Component: "config", Message: "system.developer 为重启生效项，已写入待重启", Important: false, Attrs: map[string]any{"key": "system.developer", "effect": "restart"}, RunID: ""},
		{Timestamp: at(60 * time.Second), Level: contract.LevelInfo, Kind: "audit", Code: "CONFIG_APPLIED", Component: "config", Message: "已应用 2 项配置更改（热生效）", Outcome: "ok", Important: true, ImportantReason: "配置已应用", Attrs: map[string]any{"count": 2, "restart": false, "keys": []any{"default_reasoning.idle_unload_seconds", "tts.split_threshold_runes"}}},
		{Timestamp: at(52 * time.Second), Level: contract.LevelError, Kind: "error", Code: "EXPORT_WRITE_FAILED", Component: "deck/export", Message: "导出失败：目标目录不可写，未生成最终文件", Outcome: "failed", Important: true, ImportantReason: "导出失败", Attrs: map[string]any{"format": "jsonl", "records": 1842, "destination": "local_data/exports"}},
		{Timestamp: at(40 * time.Second), Level: contract.LevelDebug, Kind: "operation", Code: "KV_SNAPSHOT_LOOKUP", Component: "runtime/kv", ModelID: "qwen-4", AgentID: "月华", Message: "命中缓存快照，复用前缀 2,400 tokens", Attrs: map[string]any{"owner": "月华", "tokens": 2400, "hit": true, "ram_mib": 2458}},
		{Timestamp: at(35 * time.Second), Level: contract.LevelInfo, Kind: "result", Code: "MODEL_DECODE", Component: "runtime/model", ModelID: "qwen-4", RunID: "1282", StepID: "1282-s3", Message: "decode 420 tok · 6.7s · 62.7 tok/s", DurationMs: 6700, Outcome: "ok", Attrs: map[string]any{"tokens": 420, "tokens_per_sec": 62.7}},
		{Timestamp: at(20 * time.Second), Level: contract.LevelInfo, Kind: "operation", Code: "MODEL_PREFILL", Component: "runtime/model", ModelID: "qwen-4", RunID: "1282", StepID: "1282-s3", Message: "prefill 1.8k tok · 4.6s", DurationMs: 4600, Outcome: "ok", Attrs: map[string]any{"tokens": 1830, "ttft_ms": 410}},
		{Timestamp: at(16 * time.Second), Level: contract.LevelError, Kind: "error", Code: "TOOL_PATH_NOT_FOUND", Component: "tool/read_file", RunID: "1279", StepID: "1279-s5", AgentID: "图像生成", Message: "path not found: output/missing/notes.md", DurationMs: 12, Outcome: "failed", Important: true, ImportantReason: "路径不存在", Attrs: map[string]any{"path": "output/missing/notes.md", "attempt": 1}, Payload: payload},
		{Timestamp: at(8 * time.Second), Level: contract.LevelInfo, Kind: "operation", Code: "STEP_TOOL_START", Component: "agent/月华", RunID: "1282", StepID: "1282-s4", AgentID: "月华", Message: "开始工具调用 read_file · output/notes.md", Attrs: map[string]any{"tool": "read_file", "target": "output/notes.md"}},
		{Timestamp: at(6 * time.Second), Level: contract.LevelWarn, Kind: "result", Code: "STEP_WAIT_TIMEOUT", Component: "agent/月华", RunID: "1282", StepID: "1282-s4", AgentID: "月华", Message: "等待工具返回超时 1.2s（第 2 次尝试）", Outcome: "retry", Important: true, ImportantReason: "等待超时", Attrs: map[string]any{"attempt": 2, "wait_ms": 1200}},
		{Timestamp: at(5 * time.Second), Level: contract.LevelWarn, Kind: "result", Code: "STEP_WAIT_TIMEOUT", Component: "agent/月华", RunID: "1282", StepID: "1282-s4", AgentID: "月华", Message: "等待工具返回超时 1.2s（第 2 次尝试）", Outcome: "retry", Important: true, ImportantReason: "等待超时", Attrs: map[string]any{"attempt": 2, "wait_ms": 1200}},
		{Timestamp: at(4 * time.Second), Level: contract.LevelWarn, Kind: "result", Code: "STEP_WAIT_TIMEOUT", Component: "agent/月华", RunID: "1282", StepID: "1282-s4", AgentID: "月华", Message: "等待工具返回超时 1.2s（第 2 次尝试）", Outcome: "retry", Important: true, ImportantReason: "等待超时", Attrs: map[string]any{"attempt": 2, "wait_ms": 1200}},
		{Timestamp: at(3 * time.Second), Level: contract.LevelInfo, Kind: "operation", Code: "STEP_TOOL_PROGRESS", Component: "tool/read_file", RunID: "1282", StepID: "1282-s4", AgentID: "月华", Message: "read_file 已读取 8192 字节 · 进度 66%", Attrs: map[string]any{"read_bytes": 8192, "percent": 66}},
		{Timestamp: at(2 * time.Second), Level: contract.LevelInfo, Kind: "state", Code: "RUN_QUEUED", Component: "chain/scheduler", RunID: "1281", AgentID: "记忆整理", Message: "记忆整理已进入队列，等待 primary 槽位", Attrs: map[string]any{"reason": "slot_busy", "slot": "primary"}},
		{Timestamp: at(1 * time.Second), Level: contract.LevelInfo, Kind: "state", Code: "NOISY_DIAGNOSTIC", Component: "runtime/scheduler", Message: "调度器心跳正常 · 活动槽位 3 / 4", Attrs: map[string]any{"active_slots": 3, "total_slots": 4}},
	}
	d.store.Load(events)
}

func (d *Demo) templateSteps(runID, kind, agent string, queued bool) []contract.Step {
	var specs []struct{ kind, name, summary string }
	switch kind {
	case "memory":
		specs = []struct{ kind, name, summary string }{
			{"message", "接收触发", "收到记忆整理任务"},
			{"memory", "读取记忆", "读取最近 48 条记忆"},
			{"model", "模型归纳", "生成摘要与偏好更新"},
			{"memory", "写入记忆", "写回 3 条记忆"},
			{"message", "完成任务", "上报整理结果"},
		}
	case "image":
		specs = []struct{ kind, name, summary string }{
			{"message", "解析提示词", "整理画面描述与约束"},
			{"model", "文本编码", "编码正向与负向提示词"},
			{"media", "图像生成", "采样 40 步 · cfg 1.0"},
			{"media", "放大与存储", "4x-AnimeSharp · 写入资源库"},
		}
	case "search":
		specs = []struct{ kind, name, summary string }{
			{"message", "提炼检索词", "拆解问题与时间范围"},
			{"model", "规划检索", "选择检索源与关键词"},
			{"tool", "抓取页面", "获取网页正文"},
			{"model", "摘要归纳", "汇总检索结果"},
			{"message", "返回答案", "输出带引用的摘要"},
		}
	default:
		specs = []struct{ kind, name, summary string }{
			{"message", "接收消息", "来自桌面端的对话请求"},
			{"memory", "组装上下文", "载入记忆 3 条 · 句柄 2 个"},
			{"model", "模型推理 qwen-4", "1.8k → 420 tok"},
			{"tool", "工具调用 read_file", "output/notes.md"},
			{"model", "模型推理 qwen-4", "等待 primary 槽位"},
			{"message", "生成回复", "组织并发送回复"},
			{"memory", "写入记忆", "提取本轮记忆"},
		}
	}
	steps := make([]contract.Step, 0, len(specs))
	for i, sp := range specs {
		st := contract.Step{
			ID: fmt.Sprintf("%s-s%d", runID, i+1), RunID: runID, Index: i + 1,
			Kind: sp.kind, Name: sp.name, Status: "queued", Summary: sp.summary,
		}
		if queued {
			st.Status = "queued"
		}
		steps = append(steps, st)
	}
	return steps
}

// DesktopSecurity 返回演示用桌面密钥与任务状态（模拟本机后端可选接口）。
func (d *Demo) DesktopSecurity(context.Context) (contract.DesktopSecurity, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.desktop, nil
}

func (d *Demo) Snapshot(_ context.Context) (contract.Snapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return contract.Snapshot{}, errors.New("演示数据源已关闭")
	}
	now := d.nowFn()
	d.advanceLocked(now)
	d.revision++
	snap := contract.Snapshot{
		Schema: contract.SchemaVersion, Revision: d.revision, Seq: d.store.LatestSeq(), GeneratedAt: now,
		Capabilities:   d.caps,
		PureServerMode: d.pureServerMode,
		Health:         d.defaultHealth(now),
		Metrics:        cloneMetrics(d.metrics),
		KV:             d.kv,
		Network:        d.network,
		LogStorage:     d.logStorageStatus(),
		Trace:          d.traceMeta,
	}
	traces := make([]contract.TurnTrace, 0, len(d.traces))
	for _, tr := range d.traces {
		cp := tr
		cp.Tools = append([]contract.ToolCallTrace(nil), tr.Tools...)
		traces = append(traces, cp)
	}
	snap.Turns = traces
	snap.Tasks = append([]contract.TaskProgress(nil), d.tasks...)
	snap.Network.Proxy.LocalIPs = append([]string(nil), d.network.Proxy.LocalIPs...)
	snap.KV.Owners = append([]contract.KVOwner(nil), d.kv.Owners...)
	snap.KV.Models = append([]contract.KVModel(nil), d.kv.Models...)
	snap.Models = append([]contract.ModelSlot(nil), d.models...)
	runs := make([]contract.Run, 0, len(d.runs))
	for _, r := range d.runs {
		cp := r
		cp.Steps = append([]contract.Step(nil), r.Steps...)
		runs = append(runs, cp)
	}
	sort.SliceStable(runs, func(i, j int) bool {
		pi, pj := runPriority(runs[i].Status), runPriority(runs[j].Status)
		if pi != pj {
			return pi < pj
		}
		return runs[i].StartedAt.After(runs[j].StartedAt)
	})
	snap.Runs = runs
	agents := append([]contract.AgentState(nil), d.agents...)
	snap.Agents = agents
	cfg := make([]contract.ConfigEntry, 0, len(d.config))
	for _, e := range d.config {
		cp := e
		cp.Options = append([]string(nil), e.Options...)
		cfg = append(cfg, cp)
	}
	snap.Config = cfg
	snap.Changes = append([]contract.Change(nil), d.changes...)
	return snap, nil
}

func runPriority(status string) int {
	switch status {
	case "running":
		return 0
	case "waiting":
		return 1
	case "queued":
		return 2
	case "failed":
		return 3
	case "cancelled":
		return 4
	case "done":
		return 5
	default:
		return 6
	}
}

func cloneMetrics(m contract.Metrics) contract.Metrics {
	m.Throughput = append([]float64(nil), m.Throughput...)
	return m
}

func (d *Demo) LatestSeq(context.Context) (uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, errors.New("演示数据源已关闭")
	}
	return d.store.LatestSeq(), nil
}

func (d *Demo) QueryLogs(_ context.Context, q contract.LogQuery) (contract.LogQueryResult, error) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return contract.LogQueryResult{}, errors.New("演示数据源已关闭")
	}
	return d.store.Query(q), nil
}

func (d *Demo) StartExport(_ context.Context, spec contract.ExportSpec) (contract.ExportJob, error) {
	return d.exports.Start(context.Background(), spec)
}

func (d *Demo) ListExports(context.Context) ([]contract.ExportJob, error) {
	return d.exports.List(), nil
}

func (d *Demo) CancelExport(_ context.Context, id string) error {
	return d.exports.Cancel(id)
}

func (d *Demo) PreviewConfig(_ context.Context, drafts map[string]any) (contract.ConfigPreview, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.previewConfigLocked(drafts), nil
}

func (d *Demo) ApplyConfig(ctx context.Context, drafts map[string]any) (contract.ConfigApplyResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.caps.Admin {
		return contract.ConfigApplyResult{Applied: false, Message: "当前会话为只读能力，不能应用配置"}, nil
	}
	preview := d.previewConfigLocked(drafts)
	if !preview.Valid {
		return contract.ConfigApplyResult{Applied: false, Preview: preview, Message: "配置校验失败，未写入任何更改"}, nil
	}
	if len(preview.Changes) == 0 {
		return contract.ConfigApplyResult{Applied: false, Preview: preview, NeedsRestart: preview.NeedsRestart, Message: "没有待应用更改"}, nil
	}
	now := d.nowFn()
	candidate := make([]contract.ConfigEntry, len(d.config))
	copy(candidate, d.config)
	for _, ch := range preview.Changes {
		for i := range candidate {
			if candidate[i].Path == ch.Path {
				candidate[i].Value = ch.NewValue
				candidate[i].Source = "本地修改"
				candidate[i].Modified = true
			}
		}
	}
	// 原子写盘 → 备份旧文件 → 回读确认；任一步失败都保留内存旧配置。
	if err := d.writeConfigAtomicLocked(candidate); err != nil {
		return contract.ConfigApplyResult{
			Applied: false, Preview: preview, NeedsRestart: preview.NeedsRestart,
			Message: "配置写入失败，未应用任何更改：" + err.Error(),
		}, nil
	}
	d.config = candidate
	keys := make([]string, 0, len(preview.Changes))
	for _, c := range preview.Changes {
		keys = append(keys, c.Path)
	}
	msg := fmt.Sprintf("已应用 %d 项配置更改", len(preview.Changes))
	if preview.NeedsRestart {
		msg += "；其中包含需重启生效项，已写入待手动重启"
	}
	ev := contract.LogEvent{
		Timestamp: now, Level: contract.LevelInfo, Kind: "audit", Code: "CONFIG_APPLIED", Component: "config",
		Message: msg, Outcome: "ok", Important: true, ImportantReason: "配置已应用",
		Attrs: map[string]any{"count": len(preview.Changes), "restart": preview.NeedsRestart, "keys": stringSliceToAny(keys)},
	}
	d.store.Append(ev)
	d.changes = append(d.changes, contract.Change{Time: now, Kind: "config", Target: filepath.Base("config"), Text: msg, Tone: "ok"})
	d.trimChangesLocked()
	_ = ctx
	return contract.ConfigApplyResult{Applied: true, NeedsRestart: preview.NeedsRestart, Preview: preview, Message: msg}, nil
}

func (d *Demo) previewConfigLocked(drafts map[string]any) contract.ConfigPreview {
	preview := contract.ConfigPreview{Valid: true}
	paths := make([]string, 0, len(drafts))
	for p := range drafts {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, path := range paths {
		idx := -1
		for i := range d.config {
			if d.config[i].Path == path {
				idx = i
				break
			}
		}
		if idx < 0 {
			preview.Valid = false
			preview.Errors = append(preview.Errors, path+": 未知配置项")
			continue
		}
		entry := d.config[idx]
		draft := drafts[path]
		if entry.Secret && (draft == nil || contract.StringValue(draft) == "" || contract.StringValue(draft) == maskedValue()) {
			continue
		}
		normalized, err := validateConfigValue(entry, draft)
		if err != nil {
			preview.Valid = false
			preview.Errors = append(preview.Errors, path+": "+err.Error())
			continue
		}
		if contract.StringValue(normalized) == contract.StringValue(entry.Value) {
			continue
		}
		ch := contract.ConfigChange{
			Path: path, OldValue: entry.Value, NewValue: normalized,
			OldText: displayConfigValue(entry, entry.Value), NewText: displayConfigValue(entry, normalized),
			Source: entry.Source, Effect: entry.Effect,
		}
		preview.Changes = append(preview.Changes, ch)
		if entry.Effect == "restart" {
			preview.NeedsRestart = true
			preview.Warnings = append(preview.Warnings, path+" 需要重启服务后生效")
		}
	}
	return preview
}

func (d *Demo) Action(_ context.Context, req contract.ActionRequest) (contract.ActionResult, error) {
	switch req.Action {
	case "run.cancel", "run.retry", "model.load", "model.unload", "kv.release", "logs.clear", "proxy.start", "proxy.stop", "desktop.unlock", "desktop.lock", "desktop.stop", "window.open", "server.mode.toggle":
		if !d.caps.Operate {
			return contract.ActionResult{OK: false, Message: "当前会话为只读能力"}, nil
		}
	case "export.cancel":
		// Export jobs can be cancelled by observers too.
	default:
		return contract.ActionResult{OK: false, Message: "不支持的操作: " + req.Action}, nil
	}
	if req.Action == "export.cancel" {
		id := req.TargetID
		if req.Params != nil {
			if v, ok := req.Params["job_id"].(string); ok && v != "" {
				id = v
			}
		}
		if err := d.exports.Cancel(id); err != nil {
			return contract.ActionResult{OK: false, Message: err.Error()}, nil
		}
		return contract.ActionResult{OK: true, Message: "已请求取消导出任务"}, nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.nowFn()
	switch req.Action {
	case "run.cancel":
		for i := range d.runs {
			r := &d.runs[i]
			if r.ID != req.TargetID {
				continue
			}
			if r.Status != "running" && r.Status != "queued" && r.Status != "waiting" {
				return contract.ActionResult{OK: false, Message: "该运行已结束，无法取消"}, nil
			}
			r.Status = "cancelled"
			r.FinishedAt = now
			r.CanCancel = false
			r.CanRetry = true
			for j := range r.Steps {
				if r.Steps[j].Status == "running" {
					r.Steps[j].Status = "cancelled"
				} else if r.Steps[j].Status == "queued" {
					r.Steps[j].Status = "skipped"
				}
			}
			d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelWarn, Kind: "audit", Code: "RUN_CANCELLED", Component: "chain/run", RunID: r.ID, AgentID: r.Agent, Message: fmt.Sprintf("运行 #%s 已被用户取消", r.ID), Outcome: "cancelled", Important: true, ImportantReason: "运行已取消", Attrs: map[string]any{"run": r.ID}})
			d.changes = append(d.changes, contract.Change{Time: now, Kind: "run", Target: r.ID, Text: "运行 #" + r.ID + " 已取消", Tone: "warn"})
			d.trimChangesLocked()
			return contract.ActionResult{OK: true, Message: "已取消运行 #" + r.ID}, nil
		}
		return contract.ActionResult{OK: false, Message: "未找到运行 #" + req.TargetID}, nil

	case "run.retry":
		var original *contract.Run
		for i := range d.runs {
			if d.runs[i].ID == req.TargetID {
				original = &d.runs[i]
				break
			}
		}
		if original == nil {
			return contract.ActionResult{OK: false, Message: "未找到运行 #" + req.TargetID}, nil
		}
		if original.Status == "running" || original.Status == "queued" || original.Status == "waiting" {
			return contract.ActionResult{OK: false, Message: "该运行仍在进行，无需重试"}, nil
		}
		sourceID := original.ID
		kind := original.Kind
		if kind == "" {
			kind = "dialogue"
		}
		agent := original.Agent
		if agent == "" {
			agent = "月华"
		}
		newRun := d.newRunLocked(kind, agent, true, now)
		d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "operation", Code: "RUN_RETRY", Component: "chain/run", RunID: newRun.ID, AgentID: agent, Message: fmt.Sprintf("已重试运行 #%s（来源 #%s）", newRun.ID, sourceID), Attrs: map[string]any{"source_run": sourceID}})
		return contract.ActionResult{OK: true, Message: "已创建重试运行 #" + newRun.ID}, nil

	case "model.load", "model.unload":
		for i := range d.models {
			m := &d.models[i]
			if m.Model != req.TargetID {
				continue
			}
			if req.Action == "model.load" {
				if m.State == "loaded" {
					return contract.ActionResult{OK: true, Message: m.Model + " 已在位"}, nil
				}
				m.State = "loaded"
				m.VRAMMiB = modelVRAM(m)
				m.LastUsed = now
				d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "MODEL_LOAD_DONE", Component: "runtime/model", ModelID: m.Model, Message: fmt.Sprintf("%s 装载成功，耗时 3.4s", m.Model), DurationMs: 3400, Outcome: "ok", Important: true, ImportantReason: "模型装载", Attrs: map[string]any{"slot": m.Slot, "vram_mib": m.VRAMMiB}})
				d.changes = append(d.changes, contract.Change{Time: now, Kind: "model", Target: m.Model, Text: m.Model + " 装载成功 3.4s", Tone: "ok"})
				d.trimChangesLocked()
				return contract.ActionResult{OK: true, Message: m.Model + " 已装载"}, nil
			}
			if m.State == "idle" {
				return contract.ActionResult{OK: true, Message: m.Model + " 已处于未装载状态"}, nil
			}
			m.State = "idle"
			m.VRAMMiB = 0
			m.ContextUsed = 0
			m.TokensPerSec = 0
			d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "MODEL_UNLOAD_DONE", Component: "runtime/model", ModelID: m.Model, Message: m.Model + " 已卸载，显存已释放，KV 快照保留", Outcome: "ok", Important: true, ImportantReason: "模型卸载", Attrs: map[string]any{"slot": m.Slot}})
			d.changes = append(d.changes, contract.Change{Time: now, Kind: "model", Target: m.Model, Text: m.Model + " 已卸载 · KV 保留", Tone: "neutral"})
			d.trimChangesLocked()
			return contract.ActionResult{OK: true, Message: m.Model + " 已卸载"}, nil
		}
		return contract.ActionResult{OK: false, Message: "未找到模型 " + req.TargetID}, nil

	case "proxy.start":
		if d.network.Proxy.Running {
			return contract.ActionResult{OK: false, Message: "HTTPS 代理已在运行"}, nil
		}
		d.network.Proxy.Running = true
		d.network.Proxy.ActiveConnections = 0
		return contract.ActionResult{OK: true, Message: "HTTPS 代理已启动：" + d.network.Proxy.URL}, nil
	case "proxy.stop":
		if !d.network.Proxy.Running {
			return contract.ActionResult{OK: true, Message: "HTTPS 代理已停止"}, nil
		}
		d.network.Proxy.Running = false
		d.network.Proxy.ActiveConnections = 0
		return contract.ActionResult{OK: true, Message: "HTTPS 代理已停止"}, nil
	case "desktop.unlock":
		key := ""
		if req.Params != nil {
			key, _ = req.Params["key"].(string)
		}
		key = strings.TrimSpace(key)
		if key == "" || key != d.desktop.Key {
			return contract.ActionResult{OK: false, Message: "桌面操作密钥不正确"}, nil
		}
		d.desktop.Unlocked = true
		return contract.ActionResult{OK: true, Message: "桌面操作已解锁"}, nil
	case "desktop.lock":
		d.desktop.Unlocked = false
		return contract.ActionResult{OK: true, Message: "桌面操作已锁定"}, nil
	case "desktop.stop":
		if !d.desktop.Running {
			return contract.ActionResult{OK: false, Message: "当前没有运行中的桌面操作"}, nil
		}
		d.desktop.Stopping = true
		return contract.ActionResult{OK: true, Message: "已请求中断桌面操作"}, nil
	case "window.open":
		id := strings.TrimSpace(req.TargetID)
		if id == "" && req.Params != nil {
			id, _ = req.Params["id"].(string)
		}
		if id == "" {
			id = "chat"
		}
		labels := map[string]string{
			"chat": "前端群聊", "crystal": "琉璃桌面", "memory": "记忆库", "database": "数据库", "float": "桌面悬浮窗",
		}
		label, ok := labels[id]
		if !ok {
			return contract.ActionResult{OK: false, Message: "未知的前端窗口标识：" + id}, nil
		}
		return contract.ActionResult{OK: true, Message: "已打开前端窗口：" + label + "（已打开时自动置前）"}, nil
	case "server.mode.toggle":
		enabled := !d.pureServerMode
		if req.Params != nil {
			if raw, ok := req.Params["enabled"]; ok {
				if value, ok := raw.(bool); ok {
					enabled = value
				}
			}
		}
		d.pureServerMode = enabled
		code, msg := "PURE_SERVER_MODE_OFF", "已关闭纯服务器模式：人格思维 Tick、前端窗口与桌宠等完整功能已恢复"
		if enabled {
			code = "PURE_SERVER_MODE_ON"
			msg = "已开启纯服务器模式：人格 Tick、前端/桌宠与人格消息交互已暂停，模型、任务与资源库保持在线"
		}
		d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "audit", Code: code, Component: "deck/action", Message: msg, Attrs: map[string]any{"enabled": enabled}})
		d.changes = append(d.changes, contract.Change{Time: now, Kind: "config", Target: "system.pure_server_mode", Text: msg, Tone: "ok"})
		d.trimChangesLocked()
		return contract.ActionResult{OK: true, Message: msg}, nil
	case "logs.clear":
		removed, err := d.store.Clear()
		if err != nil {
			return contract.ActionResult{OK: false, Message: "清空历史日志失败：" + err.Error()}, nil
		}
		return contract.ActionResult{OK: true, Message: fmt.Sprintf("已清空历史日志（%d 条）", removed)}, nil
	case "kv.release":
		oldEntries := d.kv.Entries
		d.kv.Entries = 0
		d.kv.RAMUsedMiB = 0
		d.kv.SSDUsedMiB = 0
		d.kv.Owners = nil
		d.modelByID("qwen-4").ContextUsed = 0
		d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "audit", Code: "KV_RELEASED", Component: "runtime/kv", Message: fmt.Sprintf("已释放 KV 快照 %d 份", oldEntries), Outcome: "ok", Important: true, ImportantReason: "KV 已释放", Attrs: map[string]any{"entries": oldEntries}})
		d.changes = append(d.changes, contract.Change{Time: now, Kind: "kv", Target: "all", Text: fmt.Sprintf("已释放 KV 快照 %d 份", oldEntries), Tone: "neutral"})
		d.trimChangesLocked()
		return contract.ActionResult{OK: true, Message: "已释放全部 KV 快照"}, nil
	}
	return contract.ActionResult{OK: false, Message: "未找到可执行对象"}, nil
}

func (d *Demo) modelByID(id string) *contract.ModelSlot {
	for i := range d.models {
		if d.models[i].Model == id {
			return &d.models[i]
		}
	}
	return &contract.ModelSlot{}
}

func modelVRAM(m *contract.ModelSlot) int {
	switch m.Kind {
	case "vlm":
		return 12083
	case "image":
		return 8192
	case "tts":
		return 1434
	case "tool":
		return 512
	default:
		return 1024
	}
}

func (d *Demo) advanceLocked(now time.Time) {
	if d.lastTick.IsZero() {
		d.lastTick = now
		return
	}
	dt := now.Sub(d.lastTick)
	if dt < 500*time.Millisecond {
		return
	}
	if dt > 6*time.Second {
		dt = 6 * time.Second
	}
	d.lastTick = now
	d.accumMs += dt.Milliseconds()
	for d.accumMs >= 500 {
		d.tickLocked(500, now)
		d.accumMs -= 500
	}
}

func (d *Demo) tickLocked(ms int64, now time.Time) {
	d.tickCount++
	d.ensureActiveLocked(now)
	activeIdx := -1
	for i := range d.runs {
		if d.runs[i].Status == "running" {
			activeIdx = i
			break
		}
	}
	if activeIdx >= 0 {
		r := &d.runs[activeIdx]
		r.DurationMs += ms
		stepIdx := -1
		for i := range r.Steps {
			if r.Steps[i].Status == "running" {
				stepIdx = i
				break
			}
		}
		if stepIdx < 0 {
			for i := range r.Steps {
				if r.Steps[i].Status == "queued" {
					d.startStepLocked(r, i, now)
					stepIdx = i
					break
				}
			}
		}
		if stepIdx >= 0 {
			st := &r.Steps[stepIdx]
			st.DurationMs += ms
			if st.DurationMs >= stepThresholdMs(st.Kind) {
				d.completeStepLocked(r, stepIdx, now)
			}
		}
		if r.Status == "done" && r.LastEvidence == "" {
			r.LastEvidence = "运行已完成"
		}
		if activeIdx < len(d.runs) {
			// update last evidence from current step
			for i := range r.Steps {
				if r.Steps[i].Status == "running" && r.Steps[i].Summary != "" {
					r.LastEvidence = r.Steps[i].Summary
				}
			}
		}
	}
	if d.tickCount%2 == 0 {
		d.updateMetricsLocked()
	}
	d.updateAgentsLocked(now)
	if d.tickCount%6 == 0 {
		d.ambientLogLocked(now)
	}
}

func stepThresholdMs(kind string) int64 {
	switch kind {
	case "message":
		return 500
	case "memory":
		return 800
	case "model":
		return 3500
	case "tool":
		return 5500
	case "media":
		return 4200
	default:
		return 1000
	}
}

func (d *Demo) ensureActiveLocked(now time.Time) {
	hasActive := false
	for i := range d.runs {
		if d.runs[i].Status == "running" {
			hasActive = true
			break
		}
	}
	if !hasActive {
		// promote the first queued run
		for i := range d.runs {
			r := &d.runs[i]
			if r.Status != "queued" {
				continue
			}
			r.Status = "running"
			r.StartedAt = now
			r.DurationMs = 0
			r.FinishedAt = time.Time{}
			r.CurrentStep = 0
			r.QueueReason = ""
			for j := range r.Steps {
				r.Steps[j].Status = "queued"
				r.Steps[j].Start = time.Time{}
				r.Steps[j].DurationMs = 0
			}
			d.startStepLocked(r, 0, now)
			d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "RUN_STARTED", Component: "chain/run", RunID: r.ID, AgentID: r.Agent, Message: fmt.Sprintf("运行 #%s 开始执行：%s", r.ID, r.Title), Attrs: map[string]any{"trigger": r.Trigger}})
			d.changes = append(d.changes, contract.Change{Time: now, Kind: "run", Target: r.ID, Text: "运行 #" + r.ID + " 开始", Tone: "neutral"})
			d.trimChangesLocked()
			break
		}
	}
	hasQueued := false
	for i := range d.runs {
		if d.runs[i].Status == "queued" {
			hasQueued = true
			break
		}
	}
	if !hasQueued {
		d.createQueuedLocked(now)
	}
}

func (d *Demo) createQueuedLocked(now time.Time) {
	kinds := []string{"memory", "image", "dialogue", "search"}
	agents := []string{"记忆整理", "图像生成", "琉璃", "网页搜索"}
	idx := d.cycle % len(kinds)
	d.cycle++
	kind := kinds[idx]
	agent := agents[idx]
	if kind == "dialogue" && d.cycle%2 == 0 {
		agent = "月华"
	}
	r := d.newRunLocked(kind, agent, true, now)
	d.store.Append(contract.LogEvent{Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "RUN_QUEUED", Component: "chain/scheduler", RunID: r.ID, AgentID: agent, Message: fmt.Sprintf("%s 已进入队列，等待 primary 槽位", r.Title), Attrs: map[string]any{"reason": "slot_busy", "slot": "primary"}})
}

func (d *Demo) newRunLocked(kind, agent string, queued bool, now time.Time) contract.Run {
	id := fmt.Sprintf("%d", d.nextRunID)
	d.nextRunID++
	title := titleForKind(kind)
	steps := d.templateSteps(id, kind, agent, queued)
	r := contract.Run{
		ID: id, Title: title, Kind: kind, Agent: agent, Status: "queued",
		StartedAt: now, CurrentStep: 0, TotalSteps: len(steps), QueueReason: "等待 primary 槽位",
		Trigger: "演示任务流", CanCancel: true, Steps: steps,
	}
	d.runs = append(d.runs, r)
	d.trimRunsLocked()
	return r
}

func titleForKind(kind string) string {
	switch kind {
	case "memory":
		return "记忆整理"
	case "image":
		return "图像生成"
	case "search":
		return "网页搜索"
	default:
		return "月华·对话"
	}
}

func (d *Demo) trimRunsLocked() {
	if len(d.runs) <= 10 {
		return
	}
	out := make([]contract.Run, 0, 10)
	// keep active/queued first, then newest completed/failed
	for _, r := range d.runs {
		if r.Status == "running" || r.Status == "queued" || r.Status == "waiting" {
			out = append(out, r)
		}
	}
	var recent []contract.Run
	for _, r := range d.runs {
		if r.Status != "running" && r.Status != "queued" && r.Status != "waiting" {
			recent = append(recent, r)
		}
	}
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].StartedAt.After(recent[j].StartedAt) })
	for _, r := range recent {
		if len(out) >= 10 {
			break
		}
		out = append(out, r)
	}
	d.runs = out
}

func (d *Demo) startStepLocked(r *contract.Run, idx int, now time.Time) {
	if idx < 0 || idx >= len(r.Steps) {
		return
	}
	st := &r.Steps[idx]
	st.Status = "running"
	st.Start = now
	st.DurationMs = 0
	r.CurrentStep = idx + 1
	code := "STEP_START"
	switch st.Kind {
	case "model":
		code = "STEP_MODEL_START"
	case "tool":
		code = "STEP_TOOL_START"
	case "memory":
		code = "STEP_MEMORY_START"
	case "message":
		code = "STEP_MESSAGE_START"
	}
	d.store.Append(contract.LogEvent{
		Timestamp: now, Level: contract.LevelInfo, Kind: "operation", Code: code, Component: "agent/" + r.Agent,
		RunID: r.ID, StepID: st.ID, AgentID: r.Agent, Message: fmt.Sprintf("开始步骤 %d/%d：%s", st.Index, len(r.Steps), st.Name),
		Attrs: map[string]any{"step_kind": st.Kind, "summary": st.Summary},
	})
}

func (d *Demo) completeStepLocked(r *contract.Run, idx int, now time.Time) {
	if idx < 0 || idx >= len(r.Steps) {
		return
	}
	st := &r.Steps[idx]
	st.Status = "done"
	if st.Kind == "model" {
		if st.InputTokens == 0 {
			st.InputTokens = 1640
		}
		if st.OutputTokens == 0 {
			st.OutputTokens = 380
		}
		if st.TTFTMs == 0 {
			st.TTFTMs = 390
		}
		st.Summary = fmt.Sprintf("%s → %s tok", shortTokens(st.InputTokens), shortTokens(st.OutputTokens))
	} else if st.Kind == "tool" && st.Summary == "output/notes.md" {
		st.Summary = "已读取 output/notes.md · 12,480 字节"
	}
	code := "STEP_DONE"
	switch st.Kind {
	case "model":
		code = "STEP_MODEL_DONE"
	case "tool":
		code = "STEP_TOOL_DONE"
	case "memory":
		code = "STEP_MEMORY_DONE"
	case "message":
		code = "STEP_MESSAGE_DONE"
	}
	d.store.Append(contract.LogEvent{
		Timestamp: now, Level: contract.LevelInfo, Kind: "result", Code: code, Component: "agent/" + r.Agent,
		RunID: r.ID, StepID: st.ID, AgentID: r.Agent, Message: fmt.Sprintf("步骤完成：%s · %s", st.Name, st.Summary),
		DurationMs: st.DurationMs, Outcome: "ok", Attrs: map[string]any{"step_index": st.Index},
	})
	next := idx + 1
	if next >= len(r.Steps) {
		r.Status = "done"
		r.FinishedAt = now
		r.CurrentStep = len(r.Steps)
		r.CanCancel = false
		r.CanRetry = true
		r.LastEvidence = "运行已完成"
		d.store.Append(contract.LogEvent{
			Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "RUN_DONE", Component: "chain/run",
			RunID: r.ID, AgentID: r.Agent, Message: fmt.Sprintf("运行 #%s 完成：%s（%s）", r.ID, r.Title, formatDuration(r.DurationMs)),
			DurationMs: r.DurationMs, Outcome: "ok", Important: true, ImportantReason: "运行结束",
			Attrs: map[string]any{"steps": len(r.Steps)},
		})
		d.changes = append(d.changes, contract.Change{Time: now, Kind: "run", Target: r.ID, Text: fmt.Sprintf("运行 #%s 完成 %s", r.ID, formatDuration(r.DurationMs)), Tone: "ok"})
		d.trimChangesLocked()
		return
	}
	d.startStepLocked(r, next, now)
}

func (d *Demo) updateMetricsLocked() {
	t := float64(d.tickCount) / 2
	s := math.Sin(t / 2.6)
	used := 15100 + int(260*s)
	if used > d.metrics.GPUTotalMiB {
		used = d.metrics.GPUTotalMiB
	}
	d.metrics.GPUUsedMiB = used
	d.metrics.RAMUsedMiB = 21400 + int(180*math.Sin(t/3.1))
	d.metrics.CPUPercent = clamp(18+4*math.Sin(t/1.7), 3, 96)
	d.metrics.TokensPerSec = clamp(63.2+2.8*s, 0, 999)
	d.metrics.TTFTMs = clamp(410+30*math.Sin(t/2.2), 40, 5000)
	d.metrics.KVHitRate = clamp(d.metrics.KVHitRate+0.004*math.Sin(t/2.8), 0, 1)
	if len(d.metrics.Throughput) == 0 {
		d.metrics.Throughput = []float64{d.metrics.TokensPerSec}
	} else {
		d.metrics.Throughput = append(d.metrics.Throughput[1:], d.metrics.TokensPerSec)
	}
	d.kv.HitRate = d.metrics.KVHitRate
	if len(d.kv.Owners) > 0 {
		d.kv.ReadPerMin = 1180 + int(40*math.Sin(t/2))
		d.kv.WritePerMin = 140 + int(16*math.Sin(t/1.3))
	}
	if p := d.modelByID("qwen-4"); p.Slot != "" {
		p.TokensPerSec = d.metrics.TokensPerSec
		p.TTFTMs = d.metrics.TTFTMs
	}
}

func (d *Demo) updateAgentsLocked(now time.Time) {
	for i := range d.agents {
		a := &d.agents[i]
		if a.Status == "disabled" || a.Name == "网页搜索" {
			continue
		}
		a.Status = "idle"
		a.CurrentRunID = ""
		a.CurrentStep = 0
		a.CurrentTotal = 0
	}
	for i := range d.runs {
		r := &d.runs[i]
		if r.Status != "running" && r.Status != "queued" {
			continue
		}
		ai := -1
		for j := range d.agents {
			if d.agents[j].Name == r.Agent {
				ai = j
				break
			}
		}
		if ai < 0 {
			continue
		}
		a := &d.agents[ai]
		if r.Status == "running" {
			a.Status = "running"
		} else if a.Status != "running" {
			a.Status = "waiting"
		}
		if a.CurrentRunID == "" {
			a.CurrentRunID = r.ID
			a.CurrentStep = r.CurrentStep
			a.CurrentTotal = r.TotalSteps
			a.LastActive = now
			if a.Model == "" {
				a.Model = "qwen-4"
			}
			switch a.Name {
			case "图像生成":
				a.Model = "qwen-image-2.1"
			case "网页搜索":
				a.Model = "gemma-4-12b"
			}
			if a.ContextMax > 0 {
				a.ContextPct = math.Round((float64(a.ContextUsed)/float64(a.ContextMax))*1000) / 10
			}
		}
	}
	if a := findAgent(d.agents, "月华"); a != nil && a.Status == "running" {
		if a.ContextUsed < 12400 {
			a.ContextUsed = 12400
		}
		a.MemoryWrites = 3
		a.LastTool = "read_file"
		a.LastToolOK = true
		a.LastToolMs = 1800
		if a.ContextMax > 0 {
			a.ContextPct = math.Round((float64(a.ContextUsed)/float64(a.ContextMax))*1000) / 10
		}
	}
}

func findAgent(agents []contract.AgentState, name string) *contract.AgentState {
	for i := range agents {
		if agents[i].Name == name {
			return &agents[i]
		}
	}
	return nil
}

func (d *Demo) ambientLogLocked(now time.Time) {
	idx := (d.tickCount / 6) % 4
	switch idx {
	case 0:
		tok := 1800 + (d.tickCount%5)*37
		d.store.Append(contract.LogEvent{
			Timestamp: now, Level: contract.LevelInfo, Kind: "operation", Code: "MODEL_PREFILL", Component: "runtime/model", ModelID: "qwen-4",
			Message: fmt.Sprintf("prefill %s tok · %.1fs", shortTokens(tok), 4.2+float64(tok)/10000), DurationMs: 4300, Outcome: "ok",
			Attrs: map[string]any{"tokens": tok, "ttft_ms": int(d.metrics.TTFTMs)},
		})
	case 1:
		d.store.Append(contract.LogEvent{
			Timestamp: now, Level: contract.LevelDebug, Kind: "operation", Code: "KV_SNAPSHOT_LOOKUP", Component: "runtime/kv", ModelID: "qwen-4", AgentID: "月华",
			Message: fmt.Sprintf("命中缓存快照，复用前缀 %s tokens", shortTokens(2400+(d.tickCount%3)*128)),
			Attrs:   map[string]any{"hit": true, "owner": "月华", "tokens": 2400 + (d.tickCount%3)*128},
		})
	case 2:
		d.store.Append(contract.LogEvent{
			Timestamp: now, Level: contract.LevelInfo, Kind: "result", Code: "MODEL_DECODE", Component: "runtime/model", ModelID: "qwen-4",
			Message:    fmt.Sprintf("decode %s tok · %.1f tok/s", shortTokens(420), d.metrics.TokensPerSec),
			DurationMs: 6500, Outcome: "ok", Attrs: map[string]any{"tokens": 420, "tokens_per_sec": math.Round(d.metrics.TokensPerSec*10) / 10},
		})
	case 3:
		d.store.Append(contract.LogEvent{
			Timestamp: now, Level: contract.LevelInfo, Kind: "state", Code: "HEARTBEAT", Component: "runtime/scheduler",
			Message: fmt.Sprintf("调度器心跳正常 · 活动槽位 3 / 4 · 队列 1"), Attrs: map[string]any{"active_slots": 3, "total_slots": 4, "queued": 1},
		})
	}
}

func (d *Demo) trimChangesLocked() {
	if len(d.changes) > 12 {
		d.changes = append([]contract.Change(nil), d.changes[len(d.changes)-12:]...)
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func shortTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dm%02ds", ms/60000, (ms%60000)/1000)
}

func maskedValue() string { return "••••" }

func stringSliceToAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func displayConfigValue(e contract.ConfigEntry, v any) string {
	if e.Secret {
		return "已设置"
	}
	return contract.StringValue(v)
}

func validateConfigValue(e contract.ConfigEntry, v any) (any, error) {
	if v == nil {
		return nil, errors.New("值不能为空")
	}
	switch e.Kind {
	case "bool":
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("需要 true 或 false")
		}
		return b, nil
	case "int":
		f, ok := toFloat(v)
		if !ok || math.Trunc(f) != f {
			return nil, errors.New("需要整数")
		}
		if e.Min != nil && f < *e.Min {
			return nil, fmt.Errorf("不能小于 %s", contract.StringValue(*e.Min))
		}
		if e.Max != nil && f > *e.Max {
			return nil, fmt.Errorf("不能大于 %s", contract.StringValue(*e.Max))
		}
		return int64(f), nil
	case "float":
		f, ok := toFloat(v)
		if !ok {
			return nil, errors.New("需要数字")
		}
		if e.Min != nil && f < *e.Min {
			return nil, fmt.Errorf("不能小于 %s", contract.StringValue(*e.Min))
		}
		if e.Max != nil && f > *e.Max {
			return nil, fmt.Errorf("不能大于 %s", contract.StringValue(*e.Max))
		}
		return f, nil
	case "enum":
		s := strings.TrimSpace(contract.StringValue(v))
		for _, opt := range e.Options {
			if s == opt {
				return s, nil
			}
		}
		return nil, fmt.Errorf("必须是以下值之一: %s", strings.Join(e.Options, ", "))
	case "secret", "string":
		s, ok := v.(string)
		if !ok {
			s = contract.StringValue(v)
		}
		if strings.TrimSpace(s) == "" {
			return nil, errors.New("不能为空")
		}
		return s, nil
	default:
		return v, nil
	}
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	default:
		return 0, false
	}
}

func f64p(v float64) *float64 { return &v }

func defaultConfig() []contract.ConfigEntry {
	return []contract.ConfigEntry{
		{Path: "system.developer", Group: "运行与安全", Description: "开发诊断模式：告警自动写调试快照、开放 WebView 开发者工具、启动时不自动弹出前端（不控制日志输出）；需要重启服务。", Kind: "bool", Value: false, Default: false, Source: "默认", Effect: "restart"},
		{Path: "system.allow_lan", Group: "网络与集成", Description: "允许局域网访问引擎 HTTP/WS 服务；false 时只绑定 127.0.0.1。", Kind: "bool", Value: false, Default: false, Source: "文件 · general.yaml", Effect: "restart"},
		{Path: "system.auto_https_proxy", Group: "网络与集成", Description: "启动时自动开启 HTTPS 自签证书反向代理，供外部设备接入；需要重启服务。", Kind: "bool", Value: true, Default: false, Source: "文件 · general.yaml", Effect: "restart"},
		{Path: "agent.disable_thinking", Group: "智能体与人格", Description: "禁用思考：true 时显式关闭人格回合的模型思考（月华与琉璃共用）。", Kind: "bool", Value: false, Default: false, Source: "文件 · general.yaml", Effect: "next"},
		{Path: "default_reasoning.model", Group: "模型与槽位", Description: "主推理槽位绑定的模型物理 ID。", Kind: "string", Value: "qwen-4", Default: "qwen-4", Source: "运行时覆盖", Effect: "next"},
		{Path: "default_reasoning.idle_unload_seconds", Group: "模型与槽位", Description: "主推理模型空闲多久后卸载；卸载只释放显存，KV 快照保留。", Kind: "int", Value: 900, Default: 900, Source: "文件 · models.yaml", Effect: "hot", Min: f64p(0), Max: f64p(86400), Validation: "范围 0–86400"},
		{Path: "qwen-image-2.1.steps", Group: "模型与槽位", Description: "图像生成采样步数。", Kind: "int", Value: 40, Default: 40, Source: "文件 · models.yaml", Effect: "next", Min: f64p(1), Max: f64p(100), Validation: "范围 1–100"},
		{Path: "qwen-image-2.1.cfg_scale", Group: "模型与槽位", Description: "图像生成 CFG Scale。", Kind: "float", Value: 1.0, Default: 1.0, Source: "文件 · models.yaml", Effect: "next", Min: f64p(0), Max: f64p(30), Validation: "范围 0–30"},
		{Path: "qwen-image-2.1.sampler", Group: "模型与槽位", Description: "图像生成采样器。", Kind: "enum", Value: "euler", Default: "euler", Source: "文件 · models.yaml", Effect: "next", Options: []string{"euler", "dpmpp_2m", "ddim"}},
		{Path: "tts.split_threshold_runes", Group: "模型与槽位", Description: "TTS 长文本切片阈值（Unicode 字符）。", Kind: "int", Value: 200, Default: 200, Source: "文件 · models.yaml", Effect: "hot", Min: f64p(50), Max: f64p(2000), Validation: "范围 50–2000"},
		{Path: "integrations.napcat.token", Group: "网络与集成", Description: "NapCat 接入令牌；密钥只写不读。", Kind: "secret", Value: "demo-secret-token", Source: "文件 · napcat.yaml", Effect: "next", Secret: true},
		{Path: "system.log_retention_days", Group: "高级", Description: "结构化日志本地保留天数；导出文件不受自动清理影响。", Kind: "int", Value: 14, Default: 14, Source: "默认", Effect: "hot", Min: f64p(1), Max: f64p(365), Validation: "范围 1–365"},
	}
}

type demoConfigFile struct {
	Schema    string                 `json:"schema"`
	WrittenAt time.Time              `json:"written_at"`
	Entries   []contract.ConfigEntry `json:"entries"`
}

// writeConfigAtomicLocked persists the effective demo configuration with a
// temp-file write, backup of the previous file, atomic rename and read-back.
// The caller must hold d.mu.
func (d *Demo) writeConfigAtomicLocked(candidate []contract.ConfigEntry) error {
	if strings.TrimSpace(d.stateDir) == "" {
		return errors.New("配置状态目录未设置")
	}
	dir := filepath.Join(d.stateDir, "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	now := d.nowFn()
	payload, err := json.MarshalIndent(demoConfigFile{Schema: "astral-demo-config/v1", WrittenAt: now, Entries: candidate}, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	effective := filepath.Join(dir, "effective.json")
	tmp := effective + ".part"
	if err := writeFileSync(tmp, payload, 0o600); err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmp)
		}
	}()

	backupPath := ""
	var previous []byte
	if old, err := os.ReadFile(effective); err == nil {
		previous = old
		backupDir := filepath.Join(dir, "backups")
		if err := os.MkdirAll(backupDir, 0o755); err != nil {
			return err
		}
		backupPath = filepath.Join(backupDir, "config-"+now.Format("20060102-150405.000")+".json")
		if err := writeFileSync(backupPath+".part", old, 0o600); err != nil {
			return err
		}
		if err := os.Rename(backupPath+".part", backupPath); err != nil {
			_ = os.Remove(backupPath + ".part")
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	if err := os.Rename(tmp, effective); err != nil {
		return err
	}
	cleanupTmp = false

	// 回读确认：文件内容必须与候选配置逐项一致，否则回滚到备份。
	raw, err := os.ReadFile(effective)
	if err != nil {
		d.rollbackConfigFile(effective, previous, backupPath)
		return fmt.Errorf("回读配置失败: %w", err)
	}
	var readBack demoConfigFile
	if err := json.Unmarshal(raw, &readBack); err != nil {
		d.rollbackConfigFile(effective, previous, backupPath)
		return fmt.Errorf("回读配置解析失败: %w", err)
	}
	if err := verifyConfigEntries(candidate, readBack.Entries); err != nil {
		d.rollbackConfigFile(effective, previous, backupPath)
		return fmt.Errorf("回读校验不一致: %w", err)
	}
	return nil
}

func (d *Demo) rollbackConfigFile(effective string, previous []byte, backupPath string) {
	if len(previous) > 0 {
		_ = writeFileSync(effective+".rollback", previous, 0o600)
		if err := os.Rename(effective+".rollback", effective); err == nil {
			return
		}
		_ = os.Remove(effective + ".rollback")
	}
	if backupPath != "" {
		if _, err := os.Stat(backupPath); err == nil {
			if err := os.Rename(backupPath, effective); err == nil {
				return
			}
		}
	}
	_ = os.Remove(effective)
}

func verifyConfigEntries(want, got []contract.ConfigEntry) error {
	if len(want) != len(got) {
		return fmt.Errorf("条目数不一致: 期望 %d，实际 %d", len(want), len(got))
	}
	byPath := make(map[string]contract.ConfigEntry, len(got))
	for _, e := range got {
		byPath[e.Path] = e
	}
	for _, e := range want {
		g, ok := byPath[e.Path]
		if !ok {
			return fmt.Errorf("缺少配置项 %s", e.Path)
		}
		if contract.StringValue(e.Value) != contract.StringValue(g.Value) {
			return fmt.Errorf("%s 值不一致", e.Path)
		}
		if e.Source != g.Source || e.Effect != g.Effect {
			return fmt.Errorf("%s 来源或生效方式不一致", e.Path)
		}
	}
	return nil
}

func writeFileSync(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// DefaultExportDir returns the repository-local export directory when available.
func DefaultExportDir() string {
	if v := strings.TrimSpace(os.Getenv("ASTRAL_EXPORT_DIR")); v != "" {
		return v
	}
	wd, err := os.Getwd()
	if err != nil {
		return filepath.Join("local_data", "exports")
	}
	dir := wd
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "local_data")); err == nil {
			return filepath.Join(dir, "local_data", "exports")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return filepath.Join(wd, "local_data", "exports")
}
