package memory

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeEmbedder 可编程的嵌入供应商：记录批大小与调用次数，可注入失败/延迟。
type fakeEmbedder struct {
	mu       sync.Mutex
	dim      int
	calls    int
	batches  []int
	failures int           // >0 前 N 次失败；<0 一直失败
	delay    time.Duration // 模拟慢供应商
}

func (f *fakeEmbedder) Embed(text string) ([]float32, error) {
	vecs, err := f.EmbedBatch([]string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

func (f *fakeEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	f.calls++
	f.batches = append(f.batches, len(texts))
	fail := false
	if f.failures < 0 {
		fail = true
	} else if f.failures > 0 {
		f.failures--
		fail = true
	}
	f.mu.Unlock()
	if fail {
		return nil, errors.New("embedding unavailable")
	}

	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec := make([]float32, f.dim)
		vec[0] = float32(len(text))
		vec[1] = float32(i + 1)
		out[i] = vec
	}
	return out, nil
}

func (f *fakeEmbedder) HealthCheck(context.Context) error { return nil }
func (f *fakeEmbedder) Dim() int                          { return f.dim }
func (f *fakeEmbedder) Name() string                      { return "fake" }

func (f *fakeEmbedder) stats() (calls int, batches []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]int(nil), f.batches...)
}

func waitDone(t *testing.T, done <-chan struct{}, timeout time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("等待向量化任务超时（写入路径被阻塞）")
	}
}

// 写入成功后：向量落库（BLOB + 元数据），并增量进入 HNSW。
func TestEmbedWritesColumnsAndIndex(t *testing.T) {
	fake := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) {
		c.Embedding.Model = "test-model"
		c.Embedding.Dim = 4 // 与 fake 返回的维度一致，否则索引按维度守卫跳过
	}, fake)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	mustExec(t, m, `INSERT INTO mem_facts(id, person_id, scope_id, fact_key, value_text, valid_from)
		VALUES (7, 'p1', 'group:100', '喜欢_食物', '火锅', 1000)`)

	done := make(chan struct{})
	if !m.enqueue(embedTask{kind: KindFact, id: 7, text: "喜欢_食物 火锅", done: done}) {
		t.Fatal("任务应入队")
	}
	waitDone(t, done, 2*time.Second)

	var (
		model string
		dim   int
		at    int64
		raw   []byte
	)
	if err := m.db.QueryRow(`SELECT embedding_model, embedding_dim, embedding_at, embedding
		FROM mem_facts WHERE id = 7`).Scan(&model, &dim, &at, &raw); err != nil {
		t.Fatalf("读取向量列失败: %v", err)
	}
	if model != "test-model" || dim != 4 || at <= 0 {
		t.Fatalf("向量元数据不对: model=%q dim=%d at=%d", model, dim, at)
	}
	if len(raw) != 4*4 {
		t.Fatalf("向量应为 16 字节 BLOB，实际 %d 字节", len(raw))
	}
	// fake 用文本字节长度做第一维（"喜欢_食物 火锅" = 20 字节）。
	if got := decodeVector(raw, 4); len(got) != 4 || got[0] != 20 {
		t.Fatalf("向量内容不对: %+v", got)
	}
	if m.indexFacts.size() != 1 {
		t.Fatalf("事实索引应有 1 条，实际 %d", m.indexFacts.size())
	}
	if ids := m.indexFacts.search([]float32{20, 1, 0, 0}, 1, 20); len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("索引检索应命中 id=7，实际 %+v", ids)
	}
}

// 批量硬上限：配置写 64 也只按 32 切批，且不丢任务。
func TestEmbedBatchHardLimit(t *testing.T) {
	fake := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) {
		c.Embedding.BatchSize = 64
	}, fake)
	if got := m.embedBatchLimit(); got != maxEmbedBatch {
		t.Fatalf("批量上限应为 %d，实际 %d", maxEmbedBatch, got)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	const total = 40
	dones := make([]chan struct{}, 0, total)
	for i := 1; i <= total; i++ {
		done := make(chan struct{})
		dones = append(dones, done)
		if !m.enqueue(embedTask{kind: KindFact, id: int64(i), text: "文本", done: done}) {
			t.Fatalf("第 %d 条任务入队失败", i)
		}
	}
	for _, done := range dones {
		waitDone(t, done, 3*time.Second)
	}

	calls, batches := fake.stats()
	sum := 0
	for _, n := range batches {
		if n > maxEmbedBatch {
			t.Fatalf("单批 %d 超过硬上限 %d", n, maxEmbedBatch)
		}
		sum += n
	}
	if sum != total {
		t.Fatalf("累计处理 %d 条，期望 %d（不得丢任务）", sum, total)
	}
	if calls < 2 {
		t.Fatalf("40 条应至少分 2 批，实际 %d 批", calls)
	}
}

// 连续失败触发熔断：达到阈值后不再调用供应商，任务直接降级放行。
func TestEmbedBreakerDegrades(t *testing.T) {
	fake := &fakeEmbedder{dim: 4, failures: -1}
	m := openTestMemoryWith(t, func(c *Config) {
		c.Embedding.WriteTimeoutMS = 200
	}, fake)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	for i := 1; i <= 5; i++ {
		done := make(chan struct{})
		if !m.enqueue(embedTask{kind: KindFact, id: int64(i), text: "文本", done: done}) {
			t.Fatalf("第 %d 条任务入队失败", i)
		}
		waitDone(t, done, 2*time.Second)
	}

	calls, _ := fake.stats()
	if calls != embedFailureThreshold {
		t.Fatalf("熔断后不应继续调用供应商：调用 %d 次，期望 %d", calls, embedFailureThreshold)
	}
	if m.breaker.allow(m.now()) {
		t.Fatal("连续失败后熔断器应处于打开状态")
	}
	if m.indexFacts.size() != 0 {
		t.Fatalf("失败任务不应进入索引，实际 %d 条", m.indexFacts.size())
	}
}

// 慢供应商：写入侧按 WriteTimeoutMS 放弃，不阻塞队列。
func TestEmbedTimeoutDegrades(t *testing.T) {
	fake := &fakeEmbedder{dim: 4, delay: 500 * time.Millisecond}
	m := openTestMemoryWith(t, func(c *Config) {
		c.Embedding.WriteTimeoutMS = 50
	}, fake)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	start := time.Now()
	done := make(chan struct{})
	m.enqueue(embedTask{kind: KindFact, id: 1, text: "文本", done: done})
	waitDone(t, done, 2*time.Second)
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("超时未生效：等待了 %v", elapsed)
	}

	m.breaker.mu.Lock()
	failures := m.breaker.failures
	m.breaker.mu.Unlock()
	if failures != 1 {
		t.Fatalf("超时应按一次失败计入熔断，实际 failures=%d", failures)
	}
}

// 启动重建：live 事实、情景都进索引；closed 事实与空向量被跳过；JSON 存储格式可解码。
func TestRebuildIndexesFromDB(t *testing.T) {
	m := openTestMemory(t, func(c *Config) {
		c.Embedding.Dim = 4
	})
	mustExec(t, m, `INSERT INTO mem_facts(id, person_id, scope_id, fact_key, value_text, valid_from, embedding)
		VALUES (1, 'p1', 'group:100', 'a', 'A', 1000, ?)`, encodeVector([]float32{1, 0, 0, 0}))
	mustExec(t, m, `INSERT INTO mem_facts(id, person_id, scope_id, fact_key, value_text, valid_from, embedding)
		VALUES (2, 'p1', 'group:100', 'b', 'B', 1000, ?)`, encodeVector([]float32{0, 1, 0, 0}))
	mustExec(t, m, `INSERT INTO mem_facts(id, person_id, scope_id, fact_key, value_text, valid_from)
		VALUES (3, 'p1', 'group:100', 'c', 'C', 1000)`)
	mustExec(t, m, `INSERT INTO mem_facts(id, person_id, scope_id, fact_key, value_text, valid_from, valid_to, embedding)
		VALUES (4, 'p1', 'group:100', 'd', 'D', 1000, 2000, ?)`, encodeVector([]float32{1, 0, 0, 0}))
	mustExec(t, m, `INSERT INTO mem_episodes(id, scope_id, topic, summary, msg_ids, event_ts, embedding)
		VALUES (10, 'group:100', '旅行', '去了海边', '[]', 1000, '[1,0,0,0]')`)

	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if got := m.indexFacts.size(); got != 2 {
		t.Fatalf("live 事实应有 2 条进索引，实际 %d", got)
	}
	if got := m.indexEpisodes.size(); got != 1 {
		t.Fatalf("情景应有 1 条进索引（JSON 兼容），实际 %d", got)
	}
	if ids := m.indexFacts.search([]float32{1, 0, 0, 0}, 1, 20); len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("重建后应命中 id=1，实际 %+v", ids)
	}
	if ids := m.indexEpisodes.search([]float32{1, 0, 0, 0}, 1, 20); len(ids) != 1 || ids[0] != 10 {
		t.Fatalf("情景索引应命中 id=10，实际 %+v", ids)
	}
}

// 没有嵌入供应商或模块已关闭时，向量化直接降级，不产生任何阻塞。
func TestIndexAsyncDegradesWithoutProvider(t *testing.T) {
	m := openTestMemory(t, nil)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if m.indexAsync(KindFact, 1, "文本") {
		t.Fatal("没有嵌入供应商时不应入队")
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if m.indexAsync(KindFact, 1, "文本") {
		t.Fatal("关闭后不应入队")
	}
}
