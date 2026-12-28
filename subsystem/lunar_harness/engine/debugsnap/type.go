package debugsnap

// type.go 调试快照的类型定义。

import (
	"encoding/json"
	"time"
)

// Alert 触发一次调试快照的告警事件。
type Alert struct {
	Level   string    // 日志级别：WARN / ERROR / FATAL
	Module  string    // 模块名
	Sub     string    // 子模块名（可为空）
	Message string    // 告警正文（原文完整保留，不做截断）
	At      time.Time // 触发时刻
}

// Occurrence 同一 30 分钟窗口内被合并进归档的一次告警。
type Occurrence struct {
	At      string `json:"at"`
	Level   string `json:"level"`
	Module  string `json:"module"`
	Sub     string `json:"sub,omitempty"`
	Message string `json:"message"`
}

// Meta 写入归档内 meta.json 的快照元信息。
//
// 快照是「事后排查」用的：触发原因、时间窗口、窗口内合并次数、版本与三类数据的
// 来源都必须自述清楚，否则拿到归档也不知道它对应哪些告警。
type Meta struct {
	Kind            string       `json:"kind"`
	WindowStart     string       `json:"window_start"`
	WindowEnd       string       `json:"window_end"`
	Signature       string       `json:"signature"`
	TriggeredAt     string       `json:"triggered_at"`
	LastTriggeredAt string       `json:"last_triggered_at"`
	Count           int          `json:"count"`
	Level           string       `json:"level"`
	Module          string       `json:"module"`
	Sub             string       `json:"sub,omitempty"`
	Message         string       `json:"message"`
	Version         string       `json:"version"`
	RawLogsSource   string       `json:"raw_logs_source"`
	ReasoningSource string       `json:"reasoning_source"`
	AgentsSource    string       `json:"agents_source"`
	Files           []string     `json:"files"`
	Occurrences     []Occurrence `json:"occurrences"`
	Note            string       `json:"note,omitempty"`
}

// AgentsContext 全部智能体上下文的导出载荷（agents-context.json）。
type AgentsContext struct {
	Kind        string       `json:"kind"`
	GeneratedAt string       `json:"generated_at"`
	Source      string       `json:"source"`
	Count       int          `json:"count"`
	Agents      []AgentEntry `json:"agents"`
}

// AgentEntry 单个智能体的导出结果。
type AgentEntry struct {
	ID      string          `json:"id"`
	Label   string          `json:"label,omitempty"`
	Group   string          `json:"group,omitempty"`
	Content json.RawMessage `json:"content,omitempty"` // 导出内容本身仍是 JSON
	Error   string          `json:"error,omitempty"`   // 该目标导出失败的原因（不影响其余目标）
}

// snapshotSources 三类快照数据的取数实现；测试可替换为假实现。
type snapshotSources struct {
	rawLogs   func() string
	reasoning func() (string, error)
	agents    func() (string, error)
}