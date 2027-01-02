package memory

// variable.go 记忆库常量与全局实例。

import (
	"sync"
)

const (
	// EmojiFolderRel 表情包本体目录（相对 LocalDir，目录内不再分子目录）。
	EmojiFolderRel = "multimedia/memory"
)

const (
	// RoleUser 用户发言。
	RoleUser = "user"
	// RoleAssistant 人格发言（月华 / 琉璃）。
	RoleAssistant = "assistant"
)

const (
	// TopKDefault 联想查询与表情包检索的默认总额度。
	TopKDefault = 32
	// SingleUserTopKDefault 单角色上下文查询的默认条数。
	SingleUserTopKDefault = 5
	// EmojiMatchTopK 表情包匹配参与随机挑选的候选数。
	EmojiMatchTopK = 5

	// MinSimilarity 向量检索的最低余弦相似度；低于该值的记录不返回。
	MinSimilarity = 0.35

	// EmojiPartition 表情包分区目录名。
	EmojiPartition = "EMOTIONAL_EXPRESSION"
	// UnclassifiedPartition 无归属分区目录名。
	UnclassifiedPartition = "UNCLASSIFIED_BACKBONE"

	// GroupWatch 观影链（搜索、观看视频与评论）的记忆分组。
	GroupWatch = "月华·观影"
	// GroupCreative 创作链的记忆分组。
	GroupCreative = "月华·创作"
	// GroupDiary 日记的记忆分组（月华与琉璃共享同一份，写入完整一篇正文）。
	GroupDiary = "月华·日记"

	// MaxManagedContentRunes 记忆内容管理界面单条正文的字符上限。
	// 由用户在需求中明确指定（512 字符），录入与编辑时都必须遵守。
	MaxManagedContentRunes = 512

	// MaxRetainedRunes 远期记忆库单条记忆的字符上限。
	//
	// 轮转管线必须把所有最终条目压到该上限以内：超长内容由记忆整理智能体
	// 拆成多条独立知识点，或在确认无法有效压缩后丢弃；存储层只做最后一道
	// 硬校验，绝不静默截断。
	MaxRetainedRunes = 256
)

const (
	// embeddingMarkerFile 向量重建完成标记（由 engine/database 归入 database/json）。
	embeddingMarkerFile = "memory_embedding.json"
	// embeddingBatchSize 向量重建时单次请求的文本条数。
	embeddingBatchSize = 32
	// imageEmbeddingVersion 图片记忆向量化版本。
	// 版本变化时只重算图片条目向量，不重算文本分区。
	imageEmbeddingVersion = 2
	// keywordQueryRunes 简单关键词的长度上限（超过按复杂语句处理）。
	keywordQueryRunes = 12
)

// reservedPartitionNames Windows 保留设备名：不能作为目录名（大小写不敏感）。
var reservedPartitionNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

var (
	globalStore *Store
	globalMu    sync.Mutex
)
