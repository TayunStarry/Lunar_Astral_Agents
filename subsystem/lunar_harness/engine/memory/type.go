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
// Role 取 RoleUser / RoleAssistant；MessageID 是消息稳定 ID，用于写入去重。
type ChatRecord struct {
	Speaker   string
	Role      string
	Content   string
	MessageID string
}

// RecallRequest 一轮聊天记忆召回的输入。
//
// Speaker 是本轮最后一个发言的用户，Persona 是本轮应答的人格发言名；
// Query 是本轮用户消息的合并正文。
type RecallRequest struct {
	Speaker string
	Persona string
	Query   string
}

// RecallResult 三段召回结果：发言者专属、应答者专属、全局共享额度。
//
// 每段内部按语义相关度降序，不按时间重排。
type RecallResult struct {
	Speaker []Entry
	Persona []Entry
	Global  []Entry
}

// EmojiMatch 表情包匹配结果。
type EmojiMatch struct {
	URL         string
	Description string
	Similarity  float32
}

// EmojiCandidate 待入库的表情包候选。
//
// 本体已经复制到表情包目录；Handle 指向这张图的原始资源，
// 解读直接读它已有的描述，不重复调用视觉模型。
type EmojiCandidate struct {
	// ID 候选标识
	ID string `json:"id"`
	// Rel 本体相对 LocalDir 的路径（位于表情包目录）
	Rel string `json:"rel"`
	// Handle 原图的资源句柄
	Handle string `json:"handle"`
	// Source 来源说明（如 chat-image）
	Source string `json:"source,omitempty"`
	// Timestamp 登记时间
	Timestamp int64 `json:"timestamp"`
}

// EmojiAssetInfo 表情包本体元信息。
type EmojiAssetInfo struct {
	// Rel 相对 LocalDir 的路径
	Rel string
	// Animated 是否多帧图
	Animated bool
	// Width / Height 像素画幅
	Width  int
	Height int
	// SizeBytes 文件体积
	SizeBytes int64
}

// EmojiScore 单张表情包的评分结果。
type EmojiScore struct {
	// ID 记录标识
	ID string `json:"id"`
	// URL 前端访问地址
	URL string `json:"url"`
	// HitCount 抽样记忆向量中的命中数
	HitCount int `json:"hit_count"`
	// HitRate 归一化命中率（0~1）
	HitRate float32 `json:"hit_rate"`
	// Animated 是否多帧图
	Animated bool `json:"animated"`
	// Width / Height 像素画幅
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// SizeBytes 文件体积
	SizeBytes int64 `json:"size_bytes"`
	// Quality 画幅与体积的综合质量（0~1）
	Quality float32 `json:"quality"`
	// Score 综合分数
	Score float32 `json:"score"`
}

// MemeTrimPlan 末尾淘汰方案。
type MemeTrimPlan struct {
	// LibrarySize 表情包库总量
	LibrarySize int `json:"library_size"`
	// BelowMinLibrary 是否因规模不足而跳过清理
	BelowMinLibrary bool `json:"below_min_library"`
	// Removals 本次淘汰的记录（按分数从低到高）
	Removals []EmojiScore `json:"removals"`
}

// MigrateReport 启动迁移报告。
type MigrateReport struct {
	AlreadyDone bool     `json:"already_done"`
	Partitions  []string `json:"partitions"`
	RecordCount int      `json:"record_count"`
	Version     int      `json:"version"`
}

// RebuildReport 全量向量重建报告。
type RebuildReport struct {
	Model   string `json:"model"`
	Total   int    `json:"total"`
	Updated int    `json:"updated"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
}

// ConsolidationItem 生活链整理读取的条目（带向量，供相似度分组）。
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

// collectionMeta 集合元数据（每个分区目录内的 collection.json）。
// 只记录创建时间；集合归属仍由目录名决定，不在这里重复保存名称。
type collectionMeta struct {
	CreatedAt int64 `json:"created_at"`
}

// Store 记忆库实例。
type Store struct {
	baseDir     string
	mu          sync.RWMutex
	records     map[string][]Record
	initialized bool
}

// layoutMarker 启动迁移标记文件内容。
type layoutMarker struct {
	Version     int      `json:"version"`
	MigratedAt  int64    `json:"migrated_at"`
	Partitions  []string `json:"partitions"`
	RecordCount int      `json:"record_count"`
}

// embeddingMarker 向量重建完成标记：模型名变化或出现缺向量的记录时重新触发。
type embeddingMarker struct {
	Model       string `json:"model"`
	UpdatedAt   int64  `json:"updated_at"`
	RecordCount int    `json:"record_count"`
}

// legacyDocument 旧版分片里的文档结构（只保留迁移需要的字段）。
type legacyDocument struct {
	ID           string `json:"id"`
	Type         string `json:"type,omitempty"`
	Content      string `json:"content,omitempty"`
	URL          string `json:"url,omitempty"`
	Timestamp    int64  `json:"timestamp,omitempty"`
	LegacyPrefix string `json:"legacy_prefix,omitempty"`
}

// legacyEmbedding 旧版向量分片条目。
type legacyEmbedding struct {
	ID        string    `json:"id"`
	Embedding []float32 `json:"embedding"`
}
