// Package contract defines the versioned deck/v1 observation and operation contract.
package contract

import "time"

const SchemaVersion = "deck/v1"

// Capabilities describes what the current client session may do.
type Capabilities struct {
	Observe bool `json:"observe"`
	Operate bool `json:"operate"`
	Admin   bool `json:"admin"`
}

type ServiceHealth struct {
	Online        bool      `json:"online"`
	Version       string    `json:"version"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Endpoint      string    `json:"endpoint"`
	LAN           bool      `json:"lan"`
	StartedAt     time.Time `json:"started_at"`
	Note          string    `json:"note,omitempty"`
	Demo          bool      `json:"demo,omitempty"`
}

type Metrics struct {
	GPUUsedMiB   int       `json:"gpu_used_mib"`
	GPUTotalMiB  int       `json:"gpu_total_mib"`
	RAMUsedMiB   int       `json:"ram_used_mib"`
	RAMTotalMiB  int       `json:"ram_total_mib"`
	CPUPercent   float64   `json:"cpu_percent"`
	TokensPerSec float64   `json:"tokens_per_sec"`
	TTFTMs       float64   `json:"ttft_ms"`
	P95Ms        float64   `json:"p95_ms"`
	KVHitRate    float64   `json:"kv_hit_rate"`
	ErrorRate    float64   `json:"error_rate"`
	WindowErrors int       `json:"window_errors"`
	Throughput   []float64 `json:"throughput"`
}

type Step struct {
	ID           string    `json:"id"`
	RunID        string    `json:"run_id"`
	Index        int       `json:"index"`
	ParentID     string    `json:"parent_id,omitempty"`
	Kind         string    `json:"kind"` // message, memory, model, tool, media
	Name         string    `json:"name"`
	Status       string    `json:"status"` // queued, running, waiting, done, failed, skipped, cancelled
	Start        time.Time `json:"start,omitempty"`
	DurationMs   int64     `json:"duration_ms"`
	Summary      string    `json:"summary"`
	Detail       string    `json:"detail,omitempty"`
	TTFTMs       float64   `json:"ttft_ms,omitempty"`
	InputTokens  int       `json:"input_tokens,omitempty"`
	OutputTokens int       `json:"output_tokens,omitempty"`
	Retries      int       `json:"retries,omitempty"`
	Error        string    `json:"error,omitempty"`
	WaitingOn    string    `json:"waiting_on,omitempty"`
}

type Run struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Kind         string    `json:"kind"`
	Agent        string    `json:"agent"`
	Status       string    `json:"status"` // queued, running, waiting, done, failed, cancelled
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at,omitempty"`
	DurationMs   int64     `json:"duration_ms"`
	CurrentStep  int       `json:"current_step"`
	TotalSteps   int       `json:"total_steps"`
	Error        string    `json:"error,omitempty"`
	QueueReason  string    `json:"queue_reason,omitempty"`
	Trigger      string    `json:"trigger,omitempty"`
	RetryCount   int       `json:"retry_count,omitempty"`
	Steps        []Step    `json:"steps,omitempty"`
	CanCancel    bool      `json:"can_cancel"`
	CanRetry     bool      `json:"can_retry"`
	LastEvidence string    `json:"last_evidence,omitempty"`
}

// TaskProgress 是一类后台创作任务的实时进度：绘画、音乐与资源库创作。
type TaskProgress struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"` // paint, music, creation, other
	Label     string    `json:"label"`
	Stage     string    `json:"stage,omitempty"`
	Percent   int       `json:"percent"`
	Status    string    `json:"status"` // running, done, failed
	StartedAt time.Time `json:"started_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	Error     string    `json:"error,omitempty"`
}

type ModelSlot struct {
	Slot         string    `json:"slot"`
	Model        string    `json:"model"`
	Kind         string    `json:"kind"`
	State        string    `json:"state"` // loaded, idle, loading, unloading, error
	VRAMMiB      int       `json:"vram_mib"`
	ContextUsed  int       `json:"context_used"`
	ContextMax   int       `json:"context_max"`
	TokensPerSec float64   `json:"tokens_per_sec"`
	TTFTMs       float64   `json:"ttft_ms"`
	LastUsed     time.Time `json:"last_used,omitempty"`
	Quant        string    `json:"quant,omitempty"`
	File         string    `json:"file,omitempty"`
	Sampling     string    `json:"sampling,omitempty"`
	Note         string    `json:"note,omitempty"`
	CPUOnly      bool      `json:"cpu_only,omitempty"`
}

type KVOwner struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type KVModel struct {
	Model       string `json:"model"`
	Owner       string `json:"owner,omitempty"`
	RAMEntries  int    `json:"ram_entries"`
	RAMMiB      int    `json:"ram_mib"`
	DiskEntries int    `json:"disk_entries"`
	DiskMiB     int    `json:"disk_mib"`
	Present     bool   `json:"present"`
}

type KVSummary struct {
	RAMUsedMiB  int       `json:"ram_used_mib"`
	RAMTotalMiB int       `json:"ram_total_mib"`
	SSDUsedMiB  int       `json:"ssd_used_mib"`
	SSDTotalMiB int       `json:"ssd_total_mib"`
	Entries     int       `json:"entries"`
	DiskEntries int       `json:"disk_entries,omitempty"`
	HitRate     float64   `json:"hit_rate"`
	LiveHits    int64     `json:"live_hits,omitempty"`
	Saved       int64     `json:"saved,omitempty"`
	Restored    int64     `json:"restored,omitempty"`
	Skipped     int64     `json:"skipped,omitempty"`
	Evicted     int64     `json:"evicted,omitempty"`
	DroppedBad  int64     `json:"dropped_bad,omitempty"`
	ReadPerMin  int       `json:"read_per_min"`
	WritePerMin int       `json:"write_per_min"`
	Owners      []KVOwner `json:"owners,omitempty"`
	Models      []KVModel `json:"models,omitempty"`
	PolicyNote  string    `json:"policy_note,omitempty"`
}

// ProxyStatus 是本机 HTTPS 共享代理的实时状态与可调默认值。
type ProxyStatus struct {
	Running            bool     `json:"running"`
	BackendPort        int      `json:"backend_port"`
	ProxyPort          int      `json:"proxy_port"`
	IP                 string   `json:"ip,omitempty"`
	URL                string   `json:"url,omitempty"`
	ActiveConnections  int64    `json:"active_connections"`
	DefaultBackendPort int      `json:"default_backend_port"`
	DefaultProxyPort   int      `json:"default_proxy_port"`
	DefaultIP          string   `json:"default_ip,omitempty"`
	LocalIPs           []string `json:"local_ips,omitempty"`
	AllowLAN           bool     `json:"allow_lan"`
	AutoStart          bool     `json:"auto_start"`
	Error              string   `json:"error,omitempty"`
}

// NetworkStatus 汇总远程终端接入所需的网络共享信息。
type NetworkStatus struct {
	Proxy ProxyStatus `json:"proxy"`
}

// DesktopSecurity 是本机桌面操作密钥与执行状态；仅本机控制台可读取密钥。
type DesktopSecurity struct {
	Available   bool      `json:"available"`
	Key         string    `json:"key,omitempty"`
	Unlocked    bool      `json:"unlocked"`
	Running     bool      `json:"running"`
	Stopping    bool      `json:"stopping"`
	Instruction string    `json:"instruction,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	FinishedAt  time.Time `json:"finished_at,omitempty"`
	Result      string    `json:"result,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// ToolCallTrace 是一次完整的工具调用记录（名称、参数、返回摘要与状态）。
type ToolCallTrace struct {
	Name   string    `json:"name"`
	Args   string    `json:"args,omitempty"`
	Result string    `json:"result,omitempty"`
	State  string    `json:"state"` // running, done, failed
	At     time.Time `json:"at,omitempty"`
}

// TurnTrace 是一轮模型调用的完整可读流：思考、输出与工具调用。
type TurnTrace struct {
	ID                string          `json:"id"`
	Role              string          `json:"role"`
	Model             string          `json:"model,omitempty"`
	Phase             string          `json:"phase"`
	Active            bool            `json:"active"`
	StartedAt         time.Time       `json:"started_at,omitempty"`
	FinishedAt        time.Time       `json:"finished_at,omitempty"`
	DurationMs        int64           `json:"duration_ms,omitempty"`
	Thinking          string          `json:"thinking,omitempty"`
	Content           string          `json:"content,omitempty"`
	ThinkingTruncated bool            `json:"thinking_truncated,omitempty"`
	ContentTruncated  bool            `json:"content_truncated,omitempty"`
	Tools             []ToolCallTrace `json:"tools,omitempty"`
}

// TraceSummary 描述宿主轮次缓冲的容量与淘汰情况，避免把最近片段误当完整历史。
type TraceSummary struct {
	HistoryCap int  `json:"history_cap"`
	HistoryLen int  `json:"history_len"`
	Created    int  `json:"created"`
	Dropped    int  `json:"dropped"`
	TextCap    int  `json:"text_cap"`
	Available  bool `json:"available"`
}

type Change struct {
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"` // model, config, kv, export, run
	Target string    `json:"target,omitempty"`
	Text   string    `json:"text"`
	Tone   string    `json:"tone"` // neutral, ok, warn, error
}

type AgentState struct {
	Name          string    `json:"name"`
	Kind          string    `json:"kind"`   // persona, tool, background
	Status        string    `json:"status"` // running, waiting, idle, error, disabled
	Model         string    `json:"model,omitempty"`
	ContextUsed   int       `json:"context_used"`
	ContextMax    int       `json:"context_max"`
	ContextPct    float64   `json:"context_pct"`
	LastActive    time.Time `json:"last_active,omitempty"`
	CurrentRunID  string    `json:"current_run_id,omitempty"`
	CurrentStep   int       `json:"current_step,omitempty"`
	CurrentTotal  int       `json:"current_total,omitempty"`
	ToolCount     int       `json:"tool_count"`
	LastTool      string    `json:"last_tool,omitempty"`
	LastToolOK    bool      `json:"last_tool_ok"`
	LastToolMs    int64     `json:"last_tool_ms,omitempty"`
	MemoryWrites  int       `json:"memory_writes"`
	MemoryLastAt  time.Time `json:"memory_last_at,omitempty"`
	Error         string    `json:"error,omitempty"`
	Description   string    `json:"description,omitempty"`
	MemorySummary string    `json:"memory_summary,omitempty"`
}

// ConfigEntry is one effective configuration value and its provenance.
type ConfigEntry struct {
	Path        string   `json:"path"`
	Group       string   `json:"group"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"` // bool, int, float, string, enum, secret, list
	Value       any      `json:"value"`
	Default     any      `json:"default,omitempty"`
	Source      string   `json:"source"`
	Effect      string   `json:"effect"` // hot, next, restart
	Validation  string   `json:"validation,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Options     []string `json:"options,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	Modified    bool     `json:"modified,omitempty"`
}

// LogStorageStatus reports the optional disk persistence layer behind logs.
type LogStorageStatus struct {
	Persistence     string `json:"persistence"` // memory or disk
	Dir             string `json:"dir,omitempty"`
	Segments        int    `json:"segments"`
	Bytes           int64  `json:"bytes"`
	MaxBytes        int64  `json:"max_bytes,omitempty"`
	RetentionDays   int    `json:"retention_days,omitempty"`
	DroppedSegments int    `json:"dropped_segments,omitempty"`
	DroppedEvents   int    `json:"dropped_events,omitempty"`
	CorruptLines    int    `json:"corrupt_lines,omitempty"`
	LastError       string `json:"last_error,omitempty"`
}

type Snapshot struct {
	Schema         string            `json:"schema"`
	Revision       uint64            `json:"revision"`
	Seq            uint64            `json:"seq"`
	GeneratedAt    time.Time         `json:"generated_at"`
	Capabilities   Capabilities      `json:"capabilities"`
	PureServerMode bool              `json:"pure_server_mode,omitempty"`
	Health         ServiceHealth     `json:"health"`
	Metrics        Metrics           `json:"metrics"`
	Runs           []Run             `json:"runs"`
	Models         []ModelSlot       `json:"models"`
	KV             KVSummary         `json:"kv"`
	Changes        []Change          `json:"changes"`
	Agents         []AgentState      `json:"agents"`
	Config         []ConfigEntry     `json:"config"`
	LogStorage     *LogStorageStatus `json:"log_storage,omitempty"`
	Network        NetworkStatus     `json:"network"`
	Turns          []TurnTrace       `json:"turns,omitempty"`
	Trace          TraceSummary      `json:"trace,omitempty"`
	Tasks          []TaskProgress    `json:"tasks,omitempty"`
}

// Log levels ordered from least to most severe.
const (
	LevelTrace = "TRACE"
	LevelDebug = "DEBUG"
	LevelInfo  = "INFO"
	LevelWarn  = "WARN"
	LevelError = "ERROR"
	LevelFatal = "FATAL"
)

type LogEvent struct {
	Schema          string         `json:"schema"`
	ID              string         `json:"id"`
	Seq             uint64         `json:"seq"`
	Timestamp       time.Time      `json:"ts"`
	Level           string         `json:"level"`
	Kind            string         `json:"kind"` // state, operation, result, error, audit
	Code            string         `json:"code"`
	Component       string         `json:"component"`
	Message         string         `json:"message"`
	Attrs           map[string]any `json:"attrs,omitempty"`
	RunID           string         `json:"run_id,omitempty"`
	StepID          string         `json:"step_id,omitempty"`
	AgentID         string         `json:"agent_id,omitempty"`
	ModelID         string         `json:"model_id,omitempty"`
	ParentID        string         `json:"parent_id,omitempty"`
	DurationMs      int64          `json:"duration_ms,omitempty"`
	Outcome         string         `json:"outcome,omitempty"`
	Important       bool           `json:"important,omitempty"`
	ImportantReason string         `json:"important_reason,omitempty"`
	Payload         string         `json:"payload,omitempty"`
	PayloadLines    int            `json:"payload_lines,omitempty"`
	Redacted        bool           `json:"redacted,omitempty"`
}

type LogBucket struct {
	Start     time.Time `json:"start"`
	Total     int       `json:"total"`
	Warn      int       `json:"warn"`
	Error     int       `json:"error"`
	Important int       `json:"important"`
}

type LogQueryResult struct {
	Items   []LogEvent     `json:"items"`
	Total   int            `json:"total"`
	Loaded  int            `json:"loaded"`
	HasMore bool           `json:"has_more"`
	Counts  map[string]int `json:"counts"`
	Buckets []LogBucket    `json:"buckets"`
	Query   LogQuery       `json:"query"`
}

type ExportSpec struct {
	Query          LogQuery `json:"query"`
	Selection      string   `json:"selection"` // filtered or selected
	Format         string   `json:"format"`    // jsonl, log, md, zip
	IncludePayload bool     `json:"include_payload"`
	Redaction      string   `json:"redaction"` // redact or raw
	Destination    string   `json:"destination,omitempty"`
	ScopeLabel     string   `json:"scope_label,omitempty"`
}

type ExportJob struct {
	ID         string    `json:"id"`
	Format     string    `json:"format"`
	State      string    `json:"state"` // queued, running, done, failed, cancelled
	Progress   float64   `json:"progress"`
	Processed  int       `json:"processed"`
	Total      int       `json:"total"`
	Path       string    `json:"path,omitempty"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	SizeBytes  int64     `json:"size_bytes,omitempty"`
	SHA256     string    `json:"sha256,omitempty"`
	Scope      string    `json:"scope,omitempty"`
	Redaction  string    `json:"redaction,omitempty"`
}

type ConfigChange struct {
	Path     string `json:"path"`
	OldValue any    `json:"old_value"`
	NewValue any    `json:"new_value"`
	OldText  string `json:"old_text"`
	NewText  string `json:"new_text"`
	Source   string `json:"source"`
	Effect   string `json:"effect"`
}

type ConfigPreview struct {
	Changes      []ConfigChange `json:"changes"`
	Valid        bool           `json:"valid"`
	Errors       []string       `json:"errors,omitempty"`
	Warnings     []string       `json:"warnings,omitempty"`
	NeedsRestart bool           `json:"needs_restart"`
}

type ConfigApplyResult struct {
	Applied      bool          `json:"applied"`
	NeedsRestart bool          `json:"needs_restart"`
	Preview      ConfigPreview `json:"preview"`
	Message      string        `json:"message"`
}

type ActionRequest struct {
	Page       string         `json:"page"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params,omitempty"`
}

type ActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	JobID   string `json:"job_id,omitempty"`
}
