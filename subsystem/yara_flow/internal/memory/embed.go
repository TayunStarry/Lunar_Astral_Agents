package memory

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
)

// 查询侧向量化不可用的原因：与供应商报错区分，便于日志判断降级路径。
var (
	errNoEmbedder       = errors.New("memory: 未配置嵌入模型")
	errEmbedBreakerOpen = errors.New("memory: 嵌入熔断中")
)

const (
	// queryCacheEntries 查询向量 LRU 上限（条）。
	queryCacheEntries = 256
	// queryCacheTTL 查询向量缓存有效期。
	queryCacheTTL = 5 * time.Minute
)

const (
	// embedQueueSize 后台向量化队列容量。队列满时直接丢弃并降级，不阻塞写入。
	embedQueueSize = 512
	// embedMaxAttempts 单条任务的最大尝试次数（含首次）。
	embedMaxAttempts = 3
	// embedRetryBase/embedRetryMax 失败退避的起点与上限。
	embedRetryBase = 2 * time.Second
	embedRetryMax  = 30 * time.Second
	// embedFailureThreshold 连续失败多少次后熔断；embedOpenCooldown 内不再调用供应商。
	embedFailureThreshold = 3
	embedOpenCooldown     = 60 * time.Second
)

// embedTask 一条待向量化的记忆条目。
type embedTask struct {
	kind     Kind
	id       int64
	text     string
	attempts int
	// done 仅测试/排空使用：本批次处理完（成功、失败或熔断跳过）后关闭。
	done chan struct{}
}

// embedBreaker 轻量熔断器：连续失败到阈值后打开，冷却期内直接跳过调用。
// 记忆写入不能因为嵌入服务抖动而排队堆积，所以这里选择"跳过"而不是"等待"。
type embedBreaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
}

func (b *embedBreaker) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !now.Before(b.openUntil)
}

// fail 记录一次失败；达到阈值时打开熔断并返回 true。
func (b *embedBreaker) fail(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.failures < embedFailureThreshold {
		return false
	}
	b.failures = 0
	b.openUntil = now.Add(embedOpenCooldown)
	return true
}

func (b *embedBreaker) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
}

// queryVectorCache 查询向量缓存：同一句话在 TTL 内只调一次供应商。
// 不做严格 LRU，只在容量满时淘汰最旧一条——查询侧命中率本身不高，够用即可。
type queryVectorCache struct {
	mu      sync.Mutex
	entries map[string]queryVectorEntry
}

type queryVectorEntry struct {
	vec []float32
	at  time.Time
}

func newQueryVectorCache() *queryVectorCache {
	return &queryVectorCache{entries: make(map[string]queryVectorEntry)}
}

func (c *queryVectorCache) get(key string, now time.Time) []float32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.Sub(e.at) >= queryCacheTTL {
		if ok {
			delete(c.entries, key)
		}
		return nil
	}
	return e.vec
}

func (c *queryVectorCache) put(key string, vec []float32, now time.Time) {
	if key == "" || len(vec) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= queryCacheEntries {
		var oldestKey string
		var oldest time.Time
		for k, e := range c.entries {
			if oldestKey == "" || e.at.Before(oldest) {
				oldestKey, oldest = k, e.at
			}
		}
		delete(c.entries, oldestKey)
	}
	c.entries[key] = queryVectorEntry{vec: vec, at: now}
}

// embedQuery 查询侧向量化：带超时与熔断，失败只降级（转入 FTS/过滤兜底），不阻塞对话。
// 与写入侧共用同一个熔断器：供应商整体不可用时，读侧也不必反复试探。
func (m *Memory) embedQuery(ctx context.Context, text string) ([]float32, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errNoEmbedder
	}
	if m.emb == nil {
		return nil, errNoEmbedder
	}
	now := m.now()
	if vec := m.queryCache.get(text, now); len(vec) > 0 {
		return vec, nil
	}
	if !m.breaker.allow(now) {
		return nil, errEmbedBreakerOpen
	}

	timeout := time.Duration(m.cfg.Embedding.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		vec []float32
		err error
	}
	ch := make(chan result, 1)
	go func() {
		vec, err := m.emb.Embed(text)
		ch <- result{vec: vec, err: err}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			m.breaker.fail(m.now())
			return nil, r.err
		}
		if len(r.vec) == 0 {
			m.breaker.fail(m.now())
			return nil, errors.New("memory: 嵌入返回空向量")
		}
		m.breaker.success()
		m.queryCache.put(text, r.vec, m.now())
		return r.vec, nil
	case <-cctx.Done():
		m.breaker.fail(m.now())
		return nil, cctx.Err()
	}
}

// indexAsync 把一条记忆的向量化任务放入后台队列。
// 非阻塞：嵌入未配置、模块已关闭或队列已满时直接丢弃并记日志，
// 调用方（P5 的写入路径）不会被嵌入服务拖慢；丢弃的条目没有向量，召回侧按空值跳过。
func (m *Memory) indexAsync(kind Kind, id int64, text string) bool {
	if m.emb == nil || id <= 0 || text == "" {
		return false
	}
	if kind != KindFact && kind != KindEpisode {
		return false
	}
	return m.enqueue(embedTask{kind: kind, id: id, text: text})
}

// enqueue 投递任务；队列满或已关闭时返回 false。
func (m *Memory) enqueue(task embedTask) bool {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return false
	}
	select {
	case m.embedCh <- task:
		return true
	default:
		logger.Sugar.Warnw("[记忆] 向量化队列已满，丢弃任务（该条降级为无向量）",
			"kind", task.kind.String(), "id", task.id)
		return false
	}
}

// embedBatchLimit 实际批量大小：配置值与硬上限取小，且不超过队列容量。
func (m *Memory) embedBatchLimit() int {
	limit := m.cfg.Embedding.BatchSize
	if limit <= 0 || limit > maxEmbedBatch {
		limit = maxEmbedBatch
	}
	return limit
}

// embedLoop 常驻消费向量化队列：攒批（上限 32）→ 调供应商 → 落库 + 增量更新 HNSW。
// 由 Start 启动、Close 通过 embedStop 结束，不额外引入 tick。
func (m *Memory) embedLoop() {
	defer m.embedWG.Done()
	limit := m.embedBatchLimit()
	for {
		select {
		case <-m.embedStop:
			return
		case first := <-m.embedCh:
			batch := make([]embedTask, 0, limit)
			batch = append(batch, first)
		fill:
			for len(batch) < limit {
				select {
				case task := <-m.embedCh:
					batch = append(batch, task)
				default:
					break fill
				}
			}
			m.processEmbedBatch(batch)
		}
	}
}

// processEmbedBatch 处理一批任务。任何失败都只降级不返回错误：
// 向量是派生数据，缺失只影响语义召回，不应影响记忆写入本身。
func (m *Memory) processEmbedBatch(batch []embedTask) {
	defer func() {
		for _, task := range batch {
			if task.done != nil {
				close(task.done)
			}
		}
	}()
	if len(batch) == 0 {
		return
	}

	now := m.now()
	if !m.breaker.allow(now) {
		logger.Sugar.Debugw("[记忆] 嵌入熔断中，跳过本批向量化",
			"count", len(batch), "cooldown_ms", embedOpenCooldown.Milliseconds())
		return
	}

	texts := make([]string, len(batch))
	for i, task := range batch {
		texts[i] = task.text
	}
	vecs, err := m.callEmbedBatch(texts)
	if err != nil {
		opened := m.breaker.fail(now)
		logger.Sugar.Warnw("[记忆] 向量化失败，本次降级为无向量",
			"count", len(batch), "breaker_opened", opened, "error", err)
		m.retryLater(batch)
		return
	}
	m.breaker.success()

	for i, task := range batch {
		if i >= len(vecs) || len(vecs[i]) == 0 {
			logger.Sugar.Warnw("[记忆] 向量化返回空向量", "kind", task.kind.String(), "id", task.id)
			continue
		}
		if err := m.storeVector(task.kind, task.id, vecs[i]); err != nil {
			logger.Sugar.Warnw("[记忆] 向量落库失败",
				"kind", task.kind.String(), "id", task.id, "error", err)
		}
	}
}

// callEmbedBatch 带超时地调用供应商。Provider 接口不带 ctx，
// 这里用独立 goroutine + select 保证写入侧不会被慢调用挂住。
func (m *Memory) callEmbedBatch(texts []string) ([][]float32, error) {
	timeout := time.Duration(m.cfg.Embedding.WriteTimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	type result struct {
		vecs [][]float32
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		vecs, err := m.emb.EmbedBatch(texts)
		ch <- result{vecs: vecs, err: err}
	}()

	select {
	case r := <-ch:
		return r.vecs, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// retryLater 失败退避重试；超过最大尝试次数后放弃（交由后续 backfill 兜底）。
// 重试不携带 done：首轮的等待方已经释放，不能让重试再关一次同一通道。
func (m *Memory) retryLater(batch []embedTask) {
	for _, task := range batch {
		if task.attempts+1 >= embedMaxAttempts {
			logger.Sugar.Warnw("[记忆] 向量化重试耗尽，放弃该条",
				"kind", task.kind.String(), "id", task.id)
			continue
		}
		task.attempts++
		task.done = nil
		delay := embedRetryDelay(task.attempts)
		time.AfterFunc(delay, func() { m.enqueue(task) })
	}
}

// embedRetryDelay 指数退避：2s / 4s / 8s ... 上限 30s。
func embedRetryDelay(attempt int) time.Duration {
	delay := embedRetryBase
	for i := 1; i < attempt && delay < embedRetryMax; i++ {
		delay *= 2
	}
	if delay > embedRetryMax {
		delay = embedRetryMax
	}
	return delay
}

// storeVector 把向量写回所属表并增量更新对应 HNSW 索引。
// 落库成功才进索引：DB 是唯一真源，重启重建以它为准。
func (m *Memory) storeVector(kind Kind, id int64, vec []float32) error {
	blob := encodeVector(vec)
	now := m.now().UnixMilli()
	switch kind {
	case KindFact:
		if _, err := m.db.Exec(`UPDATE mem_facts
			SET embedding = ?, embedding_model = ?, embedding_dim = ?, embedding_at = ?
			WHERE id = ?`, blob, m.cfg.Embedding.Model, len(vec), now, id); err != nil {
			return err
		}
		m.indexFacts.insert(id, vec)
		return nil
	case KindEpisode:
		if _, err := m.db.Exec(`UPDATE mem_episodes SET embedding = ? WHERE id = ?`, blob, id); err != nil {
			return err
		}
		m.indexEpisodes.insert(id, vec)
		return nil
	default:
		return nil
	}
}

// rebuildIndexes 启动时从库里已有向量重建索引。失败只降级为"索引为空"，不影响启动。
func (m *Memory) rebuildIndexes(ctx context.Context) {
	facts, err := m.loadVectors(ctx,
		`SELECT id, embedding FROM mem_facts WHERE valid_to IS NULL AND embedding IS NOT NULL`)
	if err != nil {
		logger.Sugar.Warnw("[记忆] 重建事实向量索引失败，本次降级为无索引", "error", err)
	} else {
		m.indexFacts.replace(facts)
	}

	episodes, err := m.loadVectors(ctx,
		`SELECT id, embedding FROM mem_episodes WHERE embedding IS NOT NULL`)
	if err != nil {
		logger.Sugar.Warnw("[记忆] 重建情景向量索引失败，本次降级为无索引", "error", err)
	} else {
		m.indexEpisodes.replace(episodes)
	}

	if n := m.indexFacts.size() + m.indexEpisodes.size(); n > 0 {
		logger.Sugar.Infow("[记忆] 向量索引已重建",
			"facts", m.indexFacts.size(), "episodes", m.indexEpisodes.size(), "dim", m.cfg.Embedding.Dim)
	}
}

func (m *Memory) loadVectors(ctx context.Context, query string) (map[int64][]float32, error) {
	rows, err := m.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64][]float32)
	for rows.Next() {
		var (
			id     int64
			raw    []byte
			vec    []float32
			scanEr error
		)
		if scanEr = rows.Scan(&id, &raw); scanEr != nil {
			return nil, scanEr
		}
		if vec = decodeVector(raw, m.cfg.Embedding.Dim); len(vec) == 0 {
			continue
		}
		out[id] = vec
	}
	return out, rows.Err()
}

// encodeVector 紧凑二进制编码（little-endian float32），体积是 JSON 的约三分之一。
func encodeVector(vec []float32) []byte {
	buf := make([]byte, 4*len(vec))
	for i, f := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

// decodeVector 兼容两种存储格式：
//   - 二进制 float32（写入时使用，mem_facts.embedding BLOB）；
//   - JSON 数组（mem_episodes.embedding 的文本格式）。
func decodeVector(raw []byte, dim int) []float32 {
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '[' {
		var vec []float32
		if err := json.Unmarshal(raw, &vec); err != nil {
			return nil
		}
		return vec
	}
	if dim <= 0 || len(raw) != dim*4 {
		return nil
	}
	vec := make([]float32, dim)
	for i := range vec {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return vec
}
