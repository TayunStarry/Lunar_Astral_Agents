package life

// type.go 生活体系的类型定义。

import (
	"context"
	"encoding/json"
	"time"
)

// State 生活体系持久化状态。
type State struct {
	Version int            `json:"version"`
	Date    string         `json:"date"`
	Used    map[string]int `json:"used"`
	Active  *ActiveRun     `json:"active,omitempty"`
	// LastRecords 按事件类型保存最近一次记录；同类事件只更新自己，互不顶替。
	LastRecords map[string]string `json:"last_records,omitempty"`
	WishSummary string            `json:"wish_summary"`
	// PendingEvent 工具触发的强制事件：下一 Tick 优先执行
	PendingEvent string `json:"pending_event,omitempty"`
	// PendingInstruction 强制事件的自然语言要求，用于引导智能体流程
	PendingInstruction string `json:"pending_instruction,omitempty"`
	// PendingHandles 强制事件携带的资源句柄（如故事文件、待编辑文件）
	PendingHandles []string `json:"pending_handles,omitempty"`
	// Round 正在推进的生活回合；nil 表示没有回合。
	Round *RoundState `json:"round,omitempty"`
	// LastRound 最近一次完成的回合摘要，供外部观测。
	LastRound *RoundSummary `json:"last_round,omitempty"`
	// ForumPostedAt 上次允许自主发帖的时间（Unix 秒），用于避免每轮都刷帖。
	ForumPostedAt int64 `json:"forum_posted_at,omitempty"`
	// DiaryAt 上次写完日记的时间（Unix 秒），用于 24 小时窗口约束。
	DiaryAt int64 `json:"diary_at,omitempty"`
	// CreationTopic 当前延续中的创作主题
	CreationTopic string `json:"creation_topic,omitempty"`
	// CreationFolder 当前创作项目的输出目录（相对 LocalDir）
	CreationFolder string `json:"creation_folder,omitempty"`
	// CreationHandles 上一次创作涉及的资源句柄
	CreationHandles []string `json:"creation_handles,omitempty"`
	// CreationRounds 当前主题已连续的轮次
	CreationRounds int   `json:"creation_rounds,omitempty"`
	UpdatedAt      int64 `json:"updated_at"`
}

// 回合阶段：顺序固定，一次 Tick 只推进一个阶段。
const (
	roundStageFixed      = "fixed"
	roundStageWatchlist  = "watchlist"
	roundStageBiliReply  = "bili_reply"
	roundStageForumReply = "forum_reply"
	roundStagePick       = "pick"
)

// 阶段状态。
const (
	roundStatusOK      = "ok"
	roundStatusSkipped = "skipped"
	roundStatusFailed  = "failed"
)

// RoundStep 一个回合阶段的执行结果。
type RoundStep struct {
	// Name 阶段名（fixed / watchlist / bili_reply / forum_reply / pick）
	Name string `json:"name"`
	// Status ok / skipped / failed
	Status string `json:"status"`
	// Detail 可读说明：条件未满足的原因、计数或错误
	Detail string `json:"detail,omitempty"`
}

// RoundState 正在推进的生活回合断点。
type RoundState struct {
	Stage     string      `json:"stage"`
	StartedAt int64       `json:"started_at"`
	Steps     []RoundStep `json:"steps,omitempty"`
}

// RoundSummary 一个完整回合的结果摘要（五步是否执行、各自成败、最终分支）。
type RoundSummary struct {
	StartedAt  int64       `json:"started_at"`
	FinishedAt int64       `json:"finished_at"`
	Branch     string      `json:"branch,omitempty"`
	Steps      []RoundStep `json:"steps"`
}

// ActiveRun 未完成的事件运行。
type ActiveRun struct {
	Event     string          `json:"event"`
	Step      int             `json:"step"`
	Data      json.RawMessage `json:"data,omitempty"`
	StartedAt int64           `json:"started_at"`
}

// LifeSnapshot 供对话运行时消息读取的只读快照。
type LifeSnapshot struct {
	LastRecords map[string]string
	WishSummary string
	ActiveEvent string
}

// Env 一次事件步骤可用的环境。
type Env struct {
	Now          time.Time
	MoodLabel    string
	LastRecords  map[string]string
	LastUserText string
	// Instruction 工具触发的自然语言要求；普通事件为空。
	Instruction string
	// Handles 工具触发时携带的资源句柄；普通事件为空。
	Handles []string
}

// Event 可注册的生活事件。
type Event interface {
	ID() string
	DailyQuota() int
	NewRun() EventRun
}

// EventRun 一次事件运行；Next 每次只做一个原子步骤。
type EventRun interface {
	Start(ctx context.Context, env Env) error
	Next(ctx context.Context, env Env) (EventStep, error)
	Snapshot() json.RawMessage
	Restore(json.RawMessage) error
}

// ActivityRun 可选接口：分支内部已经写出更具体的「我刚刚在干的事情」文案。
// 兜底写入点优先采用它，避免用笼统的 EventStep.Record 覆盖分支文案。
type ActivityRun interface {
	ActivityText() string
}

// skipError 条件不满足导致的早退（不是故障）：状态文案与失败区分。
type skipError struct{ reason string }

func (e *skipError) Error() string { return e.reason }

// EventStep 一个原子步骤的结果。
type EventStep struct {
	Done   bool
	Record string
	Detail string
}

// ==== 生活选择与生活发言 ====

// EventCandidate 一个仍有额度、可被生活选择智能体挑中的事件类型。
type EventCandidate struct {
	// ID 事件类型 ID（如 watch / forum / creative）
	ID string
	// Label 展示名（如「看视频」）
	Label string
	// Remaining 今日剩余额度
	Remaining int
}

// ChoiceRequest 生活选择智能体的输入：心情、当前时间与可选事件。
type ChoiceRequest struct {
	Now        time.Time
	Mood       string
	Records    []string
	Candidates []EventCandidate
}

// SpeakRequest 生活发言智能体的输入：心情、当前时间与刚刚做过的事。
type SpeakRequest struct {
	Now     time.Time
	Mood    string
	Records []string
}

// 生活发言的投递方式。
const (
	// SpeakChannelFrontend 推送到前端，并写入近期记忆。
	SpeakChannelFrontend = "frontend"
	// SpeakChannelBridge 交给通讯桥接智能体发给随机白名单群友或群聊。
	SpeakChannelBridge = "bridge"
)

// SpeakResult 生活发言智能体的输出。
type SpeakResult struct {
	// Text 月华要说的一句话
	Text string
	// Channel 投递方式：frontend / bridge
	Channel string
}

// WhitelistTarget 通讯桥接可主动投递的白名单目标。
type WhitelistTarget struct {
	// Kind group / user
	Kind string
	// ID 群号 / QQ 号
	ID int64
	// Name 群名 / 好友名
	Name string
}

// ==== 记忆整理 ====

// memoryRunData 记忆整理运行状态（仅用于事件快照与进度展示）。
type memoryRunData struct {
	Index int `json:"index"`
	Total int `json:"total"`
}
