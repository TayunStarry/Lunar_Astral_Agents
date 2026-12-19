package memory

// variable.go 记忆库常量与全局实例。

import (
	"errors"
	"sync"
)

const (
	// EmojiFolderRel 表情包本体目录（相对 LocalDir）。
	EmojiFolderRel = "multimedia/memory/表情包"
	// emojiCandidateFile 候选队列文件名（记忆库根目录下的运行状态，不属于任何分区）。
	emojiCandidateFile = "emoji_candidates.json"

	// MemeTrimSampleSize 每轮模因剪裁随机抽取的记忆向量数。
	MemeTrimSampleSize = 1000
	// MemeTrimMinLibrary 表情包库低于此规模时只处理新增入库、不执行清理。
	MemeTrimMinLibrary = 60
	// MemeTrimMaxRemoveRatio 单次淘汰数量上限（占整体表情包库比例）。
	MemeTrimMaxRemoveRatio = 0.30
	// MemeTrimScoreFloor 低于该分数才具备淘汰资格（命中率过低 / 体积或画幅过大）。
	MemeTrimScoreFloor = 0.45
	// MemeTrimGapRatio 末尾淘汰所需的评分断档比例：断档后的分数至少高出这么多。
	MemeTrimGapRatio = 0.25
)

const (
	// memeHitThreshold 记忆向量与该表情包向量视为「命中」的余弦阈值。
	memeHitThreshold = 0.62
	// memeHitSaturation 命中数达到该值即视为满命中率。
	memeHitSaturation = 3
	// memeAdmitSimilarity 新候选与既有记忆的最近邻相似度下限；更低视为无价值不入库。
	memeAdmitSimilarity = 0.45
)

// 静态图与多帧图的两套判定标准（画幅、体积）。多帧图不套用静态图标准。
const (
	// staticWarnSide 静态图长边警戒值（像素）
	staticWarnSide = 640
	// staticHardSide 静态图长边硬上限（像素）
	staticHardSide = 1280
	// staticWarnBytes 静态图体积警戒值
	staticWarnBytes = 512 << 10
	// staticHardBytes 静态图体积硬上限
	staticHardBytes = 2 << 20

	// animatedWarnSide 多帧图长边警戒值
	animatedWarnSide = 960
	// animatedHardSide 多帧图长边硬上限
	animatedHardSide = 1600
	// animatedWarnBytes 多帧图体积警戒值
	animatedWarnBytes = 3 << 20
	// animatedHardBytes 多帧图体积硬上限
	animatedHardBytes = 12 << 20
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
	// EmojiCandidateTopK 表情包匹配参与随机挑选的候选数。
	EmojiCandidateTopK = 5

	// MinSimilarity 向量检索的最低余弦相似度；低于该值的记录不返回。
	MinSimilarity = 0.35

	// EmojiPartition 表情包分区目录名。
	EmojiPartition = "EMOTIONAL_EXPRESSION"
	// UnclassifiedPartition 无归属分区目录名。
	UnclassifiedPartition = "UNCLASSIFIED_BACKBONE"

	// GroupWatch 观影链（看视频、评论、动态、B 站消息）的记忆分组。
	GroupWatch = "月华·观影"
	// GroupCreative 创作链的记忆分组。
	GroupCreative = "月华·创作"
	// GroupStoryboard 演绎链的记忆分组。
	GroupStoryboard = "月华·演绎"
	// GroupForum 互助论坛链的记忆分组。
	GroupForum = "月华·论坛"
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
	// recordsFileName 旧版分区 JSON 文件名（仅一次性布局迁移读取）。
	recordsFileName = "records.json"
	// collectionMetaFile 旧版集合元数据文件名（仅一次性布局迁移读取）。
	collectionMetaFile = "collection.json"
	// layoutMarkerFile 启动迁移完成标记（相对记忆库根目录）。
	layoutMarkerFile = "memory_layout.json"
	// embeddingMarkerFile 向量重建完成标记（相对记忆库根目录）。
	embeddingMarkerFile = "memory_embedding.json"
	// embeddingBatchSize 向量重建时单次请求的文本条数。
	embeddingBatchSize = 32
	// layoutVersion 当前磁盘布局版本（5：扁平二进制分区）。
	layoutVersion = 5
	// legacyStoreDir 旧版总库目录名。
	legacyStoreDir = "store-all"
	// legacyClusterPrefix 旧版正式簇目录前缀。
	legacyClusterPrefix = "c-"
	// migrationBackupDir 旧迁移备份目录，扫描分区时必须跳过。
	migrationBackupDir = "migration_backup"
	// legacyDocumentsPattern 旧版文档分片文件名模式。
	legacyDocumentsPattern = "documents_*.json"
	// legacyEmbeddingsPattern 旧版向量分片文件名模式。
	legacyEmbeddingsPattern = "embeddings_*.json"
	// legacyClustersFile 旧版聚类元数据文件名。
	legacyClustersFile = "clusters.json"
	// legacyMemoryMetaFile 旧版记忆库元数据文件名。
	legacyMemoryMetaFile = "memory_meta.json"
	// legacyKeywordIndexFile 旧版关键词索引文件名。
	legacyKeywordIndexFile = "keyword_index.json.gz"
	// legacyShardMetaFile 旧版分片目录内的元数据文件名。
	legacyShardMetaFile = "metadata.json"
	// keywordQueryRunes 简单关键词的长度上限（超过按复杂语句处理）。
	keywordQueryRunes = 12
)

// imageURLExtensions 判定图片 URL 的路径扩展名（小写，含点）。
var imageURLExtensions = []string{".jpg", ".jpeg", ".png", ".gif", ".webp"}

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

// ErrEmojiIrrelevant 候选描述与既有记忆毫无关联，判定为无价值、不入库。
var ErrEmojiIrrelevant = errors.New("表情包候选与既有记忆无关")
