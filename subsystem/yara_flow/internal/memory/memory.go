package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrNoScope 召回/注入缺少作用域。
var ErrNoScope = errors.New("memory: scope 不能为空")

// ErrClosed 模块已关闭。
var ErrClosed = errors.New("memory: 已关闭")

// Embedder 记忆模块需要的嵌入能力：读写都只用到这两个方法。
// 刻意不绑定 internal/embedding.Provider，避免为健康检查/名称增加适配层。
type Embedder interface {
	Embed(text string) ([]float32, error)
	EmbedBatch(texts []string) ([][]float32, error)
	Dim() int
}

// Memory 记忆模块实例。所有公开方法并发安全。
type Memory struct {
	db  *sql.DB
	cfg Config
	emb Embedder

	mu     sync.Mutex
	closed bool
	turns  map[string]*sessionState

	// 向量写入：后台队列 + 两个 HNSW 索引（事实/情景）。
	// 索引只服务语义召回；嵌入不可用时索引为空，召回侧降级，不影响写入。
	breaker       embedBreaker
	indexFacts    *vectorIndex
	indexEpisodes *vectorIndex
	queryCache    *queryVectorCache
	embedCh       chan embedTask
	embedStop     chan struct{}
	embedWG       sync.WaitGroup
	started       bool

	// 写入流水线：mem_ingest_pending 消费循环。
	// chat 允许为 nil（未配置抽取模型时保留积压，不丢消息）。
	chat  ChatModel
	botID string
	// minIngestBatch 单批最少条数；不足时继续等新消息，避免每条消息都触发一次 LLM 抽取。
	// <=0 时使用 ingestBatchSize。
	minIngestBatch int
	ingestCh       chan struct{}
	ingestStop     chan struct{}
	ingestWG       sync.WaitGroup

	// 情景整理：定期把同 scope 的相似经历合并，后台慢跑，不阻塞对话。
	consolidateStop chan struct{}
	consolidateWG   sync.WaitGroup

	// 人物事实整理：距上次满一小时且人有了新事实时，把碎片合并。
	factConsolidateStop chan struct{}
	factConsolidateWG   sync.WaitGroup
	factConsolidateMu   sync.Mutex

	now func() time.Time

	// 并发重跑分片：只消费 msg_id % shardTotal == shardIndex 的消息，多进程各跑一部分。
	shardIndex int
	shardTotal int

	// 启发式印象召回的会话级节流与缓存，键为 sessionID。
	heuristicStates map[string]*heuristicState
}

// SetShard 限定本实例消费队列的哪一片，供多进程并发重跑使用。
// total<=1 或下标越界时恢复为不分片。
func (m *Memory) SetShard(index, total int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if total <= 1 || index < 0 || index >= total {
		m.shardIndex, m.shardTotal = 0, 1
		return
	}
	m.shardIndex, m.shardTotal = index, total
}

// sessionState 会话级注入状态：轮次与最近注入条目，用于跨轮去重。
type sessionState struct {
	turn int
	seen map[[2]int64]int // (kind,itemID) → 最近注入轮次
}

// Open 打开记忆模块。
// db 必须是已完成迁移的主库连接（mem_facts / mem_episodes 必须存在）；
// emb 允许为 nil（嵌入不可用时退回关键词兜底）。
func Open(ctx context.Context, cfg Config, db *sql.DB, emb Embedder) (*Memory, error) {
	if db == nil {
		return nil, errors.New("memory: db 不能为空")
	}
	if err := checkSchema(ctx, db); err != nil {
		return nil, err
	}
	cfg = cfg.withDefaults()
	return &Memory{
		db:                  db,
		cfg:                 cfg,
		emb:                 emb,
		turns:               make(map[string]*sessionState),
		indexFacts:          newVectorIndex(cfg.Embedding.Dim),
		indexEpisodes:       newVectorIndex(cfg.Embedding.Dim),
		queryCache:          newQueryVectorCache(),
		embedCh:             make(chan embedTask, embedQueueSize),
		embedStop:           make(chan struct{}),
		ingestCh:            make(chan struct{}, 1),
		ingestStop:          make(chan struct{}),
		consolidateStop:     make(chan struct{}),
		factConsolidateStop: make(chan struct{}),
		now:                 time.Now,
	}, nil
}

// Start 标记模块就绪：从库里的 live 行重建向量索引，并启动后台向量化队列。
// 只起一个队列消费者，不引入常驻 tick；重建失败只降级（索引为空），不阻断启动。
func (m *Memory) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}
	if m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = true
	m.mu.Unlock()

	m.rebuildIndexes(ctx)

	m.embedWG.Add(1)
	go m.embedLoop()

	m.ingestWG.Add(1)
	go m.ingestLoop()

	m.consolidateWG.Add(1)
	go m.consolidateLoop()

	m.factConsolidateWG.Add(1)
	go m.factConsolidateLoop()
	return nil
}

// Close 关闭模块：停止写入与向量化队列并等待当前批次收尾。不关闭外部传入的 db（由 storage 统一管理）。
func (m *Memory) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	if m.started {
		close(m.embedStop)
		close(m.ingestStop)
		close(m.consolidateStop)
		close(m.factConsolidateStop)
	}
	m.turns = nil
	m.mu.Unlock()

	m.ingestWG.Wait()
	m.embedWG.Wait()
	m.consolidateWG.Wait()
	m.factConsolidateWG.Wait()
	return nil
}

// checkSchema 确认新模块依赖的表已就绪，避免运行期才报 "no such table"。
func checkSchema(ctx context.Context, db *sql.DB) error {
	for _, table := range []string{"mem_facts", "mem_episodes", "mem_ingest_pending"} {
		var n int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
			return fmt.Errorf("memory: 检查表 %s 失败: %w", table, err)
		}
		if n == 0 {
			return fmt.Errorf("memory: 缺少表 %s，请先执行数据库迁移", table)
		}
	}
	return nil
}

// stateLocked 取会话状态；调用方必须已持锁。
func (m *Memory) stateLocked(sessionID string) *sessionState {
	if m.turns == nil {
		m.turns = make(map[string]*sessionState)
	}
	st := m.turns[sessionID]
	if st == nil {
		st = &sessionState{seen: make(map[[2]int64]int)}
		m.turns[sessionID] = st
	}
	return st
}

// nextTurn 返回本轮轮次：调用方显式给出时以其为准，否则按会话自增。
func (m *Memory) nextTurn(sessionID string, provided int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(sessionID)
	if provided > 0 {
		st.turn = provided
		return provided
	}
	st.turn++
	return st.turn
}

// DeleteEpisodesByScope 清空某作用域下的全部情景（forget_memory 用）。
// 索引里的旧 key 由召回侧按主键回查时自然过滤，不额外重建索引。
func (m *Memory) DeleteEpisodesByScope(ctx context.Context, scopeID string) (int64, error) {
	if scopeID == "" {
		return 0, ErrNoScope
	}
	res, err := m.db.ExecContext(ctx, `DELETE FROM mem_episodes WHERE scope_id = ?`, scopeID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
