package memory

// type.go 记忆库类型定义。

import "sync"

// Record 一条落盘记忆。
//
// 归属（发言人）由所在目录决定；Role 区分这条发言是用户说的还是人格说的。
// 月华与琉璃的发言始终是 RoleAssistant，只靠正文里的用户前缀区分是谁。
type Record struct {
	ID        string    `json:"id"`
	Role      string    `json:"role,omitempty"`
	Content   string    `json:"content,omitempty"`
	URL       string    `json:"url,omitempty"`
	Timestamp int64     `json:"timestamp"`
	Embedding []float32 `json:"embedding,omitempty"`
}

// partitionedRecord 内部排序单元：记录 + 所在分区名（由目录名派生，不落盘）。
type partitionedRecord struct {
	Partition string
	Record    Record
}

// Entry 检索结果条目。
type Entry struct {
	ID         string
	Namespace  string
	Role       string
	Content    string
	URL        string
	Timestamp  int64
	Similarity float32
}

// ChatRecord 一条待入库的聊天发言。
//
// Speaker 是发言人目录名（用户昵称，或月华 / 琉璃）；
// Role 取 RoleUser / RoleAssistant；MessageID 是消息稳定 ID，用于写入去重；
// Timestamp 是原始发言时间（秒），<=0 时按入档时间兜底。
type ChatRecord struct {
	Speaker   string
	Role      string
	Content   string
	MessageID string
	Timestamp int64
}

// SpeakerMemory 某位发言人的记忆统计（不含正文）。
type SpeakerMemory struct {
	// Records 该发言人分区中的有效聊天记录数（用户分区为用户发言，人格分区为人格发言）。
	Records int
	// LastTimestamp 该分区最近一条记录的时间（秒）；没有记录时为 0。
	LastTimestamp int64
}

// EmojiMatch 表情包匹配结果。
type EmojiMatch struct {
	URL        string
	Similarity float32
}

// RebuildReport 全量向量重建报告。
type RebuildReport struct {
	Model   string `json:"model"`
	Total   int    `json:"total"`
	Updated int    `json:"updated"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
}

// ConsolidationItem 日记生成 / 记忆导出读取的条目（带向量，供相似度分组）。
type ConsolidationItem struct {
	ID        string
	Namespace string
	Content   string
	Timestamp int64
	Embedding []float32
}

// Collection 记忆集合概览（内容管理界面使用）。
type Collection struct {
	Name      string `json:"name"`
	Count     int    `json:"count"`
	CreatedAt int64  `json:"created_at"`
}

// ManagedRecord 集合内单条记忆（不含向量，避免把大数组带出存储层）。
type ManagedRecord struct {
	ID        string `json:"id"`
	Content   string `json:"content,omitempty"`
	URL       string `json:"url,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// UserImpression 某个用户分区的“之前聊过啥”的粗略印象。
//
// 它是从该用户记忆向量反向理解后聚合出的派生缓存，不是第二套跨轮语义记忆；
// 详情仍由记忆库检索，印象仅用于人格运行时消息提供大致上下文。
type UserImpression struct {
	Impression    string `json:"impression"`
	GeneratedAt   int64  `json:"generated_at"`
	MemoryCount   int    `json:"memory_count"`
	LastTimestamp int64  `json:"last_timestamp,omitempty"`
	SampleCount   int    `json:"sample_count,omitempty"`
}

// Store 记忆库实例。
type Store struct {
	// localDir 数据根目录（LocalDir）；分区二进制在 database/bin，
	// 元数据 JSON 在 database/json，统一由 engine/database 解析路径。
	localDir    string
	mu          sync.RWMutex
	records     map[string][]Record
	createdAt   map[string]int64
	topics      *topicState
	impressions map[string]UserImpression
	initialized bool

	// 用户印象刷新串行化与异步去重（避免对话每轮重复触发同一用户的刷新）。
	impressionMu       sync.Mutex
	impressionInflight map[string]bool
	impressionLastTry  map[string]int64
}

// embeddingMarker 向量重建完成标记：模型名或图片向量化版本变化时重新触发。
type embeddingMarker struct {
	Model        string `json:"model"`
	ImageVersion int    `json:"image_version,omitempty"`
	UpdatedAt    int64  `json:"updated_at"`
	RecordCount  int    `json:"record_count"`
}
