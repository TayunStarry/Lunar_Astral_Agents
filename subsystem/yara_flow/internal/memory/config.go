package memory

// Config 记忆模块配置。
// 只保留真正会影响行为的项：嵌入、召回数量/阈值、被动注入预算。
type Config struct {
	Enabled   bool            `mapstructure:"enabled"`
	Embedding EmbeddingConfig `mapstructure:"embedding"`
	Recall    RecallConfig    `mapstructure:"recall"`
	Inject    InjectConfig    `mapstructure:"inject"`
}

// EmbeddingConfig 嵌入调用策略。
type EmbeddingConfig struct {
	Task           string `mapstructure:"task"`             // 模型任务名，默认 embedding
	Model          string `mapstructure:"model"`            // 写入 embedding_model 列的模型标识
	Dim            int    `mapstructure:"dim"`              // 向量维度，默认 1024
	BatchSize      int    `mapstructure:"batch_size"`       // 单次批量上限，默认 32，硬上限 32
	TimeoutMS      int    `mapstructure:"timeout_ms"`       // 查询侧超时，默认 1500
	WriteTimeoutMS int    `mapstructure:"write_timeout_ms"` // 写入侧超时，默认 5000
}

// maxEmbedBatch 单次嵌入调用的硬上限。
// 配置写大了也只按 32 切批：多数供应商在更大批量上会拒绝或超时。
const maxEmbedBatch = 32

// recallCandidateMultiplier HNSW 候选放大倍数：先取 4K，再按 scope/人过滤。
const recallCandidateMultiplier = 4

// RecallConfig 召回策略。
type RecallConfig struct {
	TopK             int     `mapstructure:"top_k"`
	MinScore         float32 `mapstructure:"min_score"`
	EpisodeDecayDays int     `mapstructure:"episode_decay_days"`
	// SparseTriggerScore 语义最高分低于该值时补跑 FTS 稀疏通道（auto 模式）。
	SparseTriggerScore float32            `mapstructure:"sparse_trigger_score"`
	Fusion             RecallFusionConfig `mapstructure:"fusion"`
}

// RecallFusionConfig 语义与 FTS 两路的 RRF 融合参数。
type RecallFusionConfig struct {
	VectorWeight float64 `mapstructure:"vector_weight"`
	BM25Weight   float64 `mapstructure:"bm25_weight"`
	RRFK         int     `mapstructure:"rrf_k"`
}

// InjectConfig 被动注入预算。
type InjectConfig struct {
	Enabled     bool `mapstructure:"enabled"`
	MaxChars    int  `mapstructure:"max_chars"`
	MaxFacts    int  `mapstructure:"max_facts"`
	MaxEpisodes int  `mapstructure:"max_episodes"`
	MaxRaw      int  `mapstructure:"max_raw"`
	DedupeTurns int  `mapstructure:"dedupe_turns"`
	// Heuristic 启发式印象召回：按最近聊天生成印象再检索，默认关闭。
	Heuristic HeuristicConfig `mapstructure:"heuristic"`
}

// HeuristicConfig 启发式印象召回的触发与预算。
type HeuristicConfig struct {
	Enabled            bool `mapstructure:"enabled"`
	WindowSize         int  `mapstructure:"window_size"`
	Limit              int  `mapstructure:"limit"`
	MaxChars           int  `mapstructure:"max_chars"`
	MinIntervalSeconds int  `mapstructure:"min_interval_seconds"`
	MinNewMessages     int  `mapstructure:"min_new_messages"`
	CacheTTLSeconds    int  `mapstructure:"cache_ttl_seconds"`
}

// DefaultConfig 返回可用的默认配置。
func DefaultConfig() Config {
	return Config{
		Enabled: true,
		Embedding: EmbeddingConfig{
			Task:           "embedding",
			Dim:            1024,
			BatchSize:      32,
			TimeoutMS:      1500,
			WriteTimeoutMS: 5000,
		},
		Recall: RecallConfig{
			TopK:               3,
			MinScore:           0.35,
			EpisodeDecayDays:   30,
			SparseTriggerScore: 0.45,
			Fusion: RecallFusionConfig{
				VectorWeight: 0.7,
				BM25Weight:   0.3,
				RRFK:         60,
			},
		},
		Inject: InjectConfig{
			Enabled:     true,
			MaxChars:    900,
			MaxFacts:    3,
			MaxEpisodes: 2,
			MaxRaw:      0,
			DedupeTurns: 3,
			Heuristic: HeuristicConfig{
				Enabled:            false,
				WindowSize:         20,
				Limit:              3,
				MaxChars:           900,
				MinIntervalSeconds: 180,
				MinNewMessages:     60,
				CacheTTLSeconds:    300,
			},
		},
	}
}

// withDefaults 补齐零值，调用方只需给出与默认值不同的项。
func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.Embedding.Task == "" {
		c.Embedding.Task = d.Embedding.Task
	}
	if c.Embedding.Dim <= 0 {
		c.Embedding.Dim = d.Embedding.Dim
	}
	if c.Embedding.BatchSize <= 0 {
		c.Embedding.BatchSize = d.Embedding.BatchSize
	}
	if c.Embedding.TimeoutMS <= 0 {
		c.Embedding.TimeoutMS = d.Embedding.TimeoutMS
	}
	if c.Embedding.WriteTimeoutMS <= 0 {
		c.Embedding.WriteTimeoutMS = d.Embedding.WriteTimeoutMS
	}
	if c.Recall.TopK <= 0 {
		c.Recall.TopK = d.Recall.TopK
	}
	if c.Recall.MinScore <= 0 {
		c.Recall.MinScore = d.Recall.MinScore
	}
	if c.Recall.EpisodeDecayDays <= 0 {
		c.Recall.EpisodeDecayDays = d.Recall.EpisodeDecayDays
	}
	if c.Recall.SparseTriggerScore <= 0 {
		c.Recall.SparseTriggerScore = d.Recall.SparseTriggerScore
	}
	if c.Recall.Fusion.VectorWeight <= 0 {
		c.Recall.Fusion.VectorWeight = d.Recall.Fusion.VectorWeight
	}
	if c.Recall.Fusion.BM25Weight <= 0 {
		c.Recall.Fusion.BM25Weight = d.Recall.Fusion.BM25Weight
	}
	if c.Recall.Fusion.RRFK <= 0 {
		c.Recall.Fusion.RRFK = d.Recall.Fusion.RRFK
	}
	if c.Inject.MaxChars <= 0 {
		c.Inject.MaxChars = d.Inject.MaxChars
	}
	if c.Inject.MaxFacts <= 0 {
		c.Inject.MaxFacts = d.Inject.MaxFacts
	}
	if c.Inject.MaxEpisodes <= 0 {
		c.Inject.MaxEpisodes = d.Inject.MaxEpisodes
	}
	if c.Inject.MaxRaw <= 0 {
		c.Inject.MaxRaw = d.Inject.MaxRaw
	}
	if c.Inject.DedupeTurns <= 0 {
		c.Inject.DedupeTurns = d.Inject.DedupeTurns
	}
	if c.Inject.Heuristic.WindowSize <= 0 {
		c.Inject.Heuristic.WindowSize = d.Inject.Heuristic.WindowSize
	}
	if c.Inject.Heuristic.Limit <= 0 {
		c.Inject.Heuristic.Limit = d.Inject.Heuristic.Limit
	}
	if c.Inject.Heuristic.MaxChars <= 0 {
		c.Inject.Heuristic.MaxChars = d.Inject.Heuristic.MaxChars
	}
	if c.Inject.Heuristic.MinIntervalSeconds <= 0 {
		c.Inject.Heuristic.MinIntervalSeconds = d.Inject.Heuristic.MinIntervalSeconds
	}
	if c.Inject.Heuristic.MinNewMessages <= 0 {
		c.Inject.Heuristic.MinNewMessages = d.Inject.Heuristic.MinNewMessages
	}
	if c.Inject.Heuristic.CacheTTLSeconds <= 0 {
		c.Inject.Heuristic.CacheTTLSeconds = d.Inject.Heuristic.CacheTTLSeconds
	}
	return c
}
