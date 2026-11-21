package memory

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const testSchema = `
CREATE TABLE messages (
  id          INTEGER PRIMARY KEY,
  group_id    TEXT NOT NULL DEFAULT '',
  sender_id   TEXT NOT NULL DEFAULT '',
  sender_name TEXT NOT NULL DEFAULT '',
  content     TEXT NOT NULL DEFAULT '',
  direction   TEXT NOT NULL DEFAULT '',
  timestamp   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE mem_facts (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  person_id      TEXT NOT NULL,
  scope_id       TEXT NOT NULL DEFAULT '',
  fact_key       TEXT NOT NULL,
  value_text     TEXT NOT NULL,
  value_note     TEXT NOT NULL DEFAULT '',
  subject_role   TEXT NOT NULL DEFAULT 'human',
  speaker_id     TEXT NOT NULL DEFAULT '',
  source_msg_ids TEXT NOT NULL DEFAULT '[]',
  confidence     REAL NOT NULL DEFAULT 0.5,
  sensitivity    TEXT NOT NULL DEFAULT '',
  valid_from     INTEGER NOT NULL,
  valid_to       INTEGER,
  invalidated_at INTEGER,
  close_reason   TEXT NOT NULL DEFAULT '',
  first_seen_ts  INTEGER NOT NULL DEFAULT 0,
  last_seen_ts   INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL DEFAULT 0,
  evidence_quote TEXT NOT NULL DEFAULT '',
  quote_start    INTEGER NOT NULL DEFAULT -1,
  quote_end      INTEGER NOT NULL DEFAULT -1,
  embedding       BLOB,
  embedding_model TEXT NOT NULL DEFAULT '',
  embedding_dim   INTEGER NOT NULL DEFAULT 0,
  embedding_at    INTEGER NOT NULL DEFAULT 0,
  cardinality     TEXT NOT NULL DEFAULT 'set',
  conflict_group  TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL DEFAULT 'active',
  superseded_by   INTEGER,
  authority       TEXT NOT NULL DEFAULT 'direct_user',
  object_person_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE mem_fact_transitions (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  old_fact_id     INTEGER,
  new_fact_id     INTEGER,
  transition_type TEXT NOT NULL,
  reason          TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL
);
CREATE TABLE mem_state (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE mem_episodes (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  scope_id        TEXT NOT NULL,
  topic           TEXT NOT NULL DEFAULT '',
  summary         TEXT NOT NULL,
  msg_ids         TEXT NOT NULL DEFAULT '[]',
  event_ts        INTEGER NOT NULL,
  last_seen_ts    INTEGER NOT NULL DEFAULT 0,
  importance      REAL NOT NULL DEFAULT 0.5,
  strength        REAL NOT NULL DEFAULT 1.0,
  subject_role    TEXT NOT NULL DEFAULT 'human',
  owner_person_id TEXT NOT NULL DEFAULT '',
  owner_role      TEXT NOT NULL DEFAULT '',
  start_ts        INTEGER NOT NULL DEFAULT 0,
  end_ts          INTEGER NOT NULL DEFAULT 0,
  msg_count       INTEGER NOT NULL DEFAULT 0,
  char_len        INTEGER NOT NULL DEFAULT 0,
  kind            TEXT NOT NULL DEFAULT '',
  title_src       TEXT NOT NULL DEFAULT '',
  embedding       BLOB,
  created_at      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE mem_ingest_pending (
  msg_id         INTEGER PRIMARY KEY,
  created_at     INTEGER NOT NULL,
  reason         TEXT NOT NULL DEFAULT '',
  attempts       INTEGER NOT NULL DEFAULT 0,
  abandoned_at   INTEGER,
  abandon_reason TEXT NOT NULL DEFAULT ''
);
CREATE TABLE mem_profiles (
  person_id     TEXT PRIMARY KEY,
  text          TEXT NOT NULL,
  fact_ids      TEXT NOT NULL DEFAULT '[]',
  version       INTEGER NOT NULL DEFAULT 1,
  manual_edited INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL
);
CREATE TABLE mem_members (
  scope_id     TEXT NOT NULL,
  person_id    TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  role         TEXT NOT NULL DEFAULT 'human',
  role_source  TEXT NOT NULL DEFAULT 'auto',
  updated_at   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(scope_id, person_id)
);
`

func openTestMemory(t *testing.T, mutate func(*Config)) *Memory {
	return openTestMemoryWith(t, mutate, nil)
}

func openTestMemoryWith(t *testing.T, mutate func(*Config), emb Embedder) *Memory {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(testSchema); err != nil {
		t.Fatalf("建测试表失败: %v", err)
	}
	cfg := DefaultConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	m, err := Open(context.Background(), cfg, db, emb)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	// 测试里消息很少，关掉攒批下限，直接消费。
	m.minIngestBatch = 1
	// 先停队列再关库：Close 注册在 db.Close 之后，按 LIFO 会先执行。
	t.Cleanup(func() { m.Close() })
	return m
}

func mustExec(t *testing.T, m *Memory, q string, args ...any) {
	t.Helper()
	if _, err := m.db.Exec(q, args...); err != nil {
		t.Fatalf("执行 SQL 失败: %v (sql=%s)", err, q)
	}
}

func TestRecallFiltersScopeAndPerson(t *testing.T) {
	m := openTestMemory(t, nil)

	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1'),(2,'100','p1'),(3,'200','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from) VALUES
		('p1','group:100','喜欢_食物','火锅','p1','[1]',0.9,?),
		('p1','group:100','职业','学生','p1','[2]',0.6,?),
		('p2','group:100','喜欢_食物','面条','p2','[1]',0.8,?),
		('p1','group:200','喜欢_食物','烧烤','p1','[3]',0.9,?)`, now, now, now, now)

	items, err := m.Recall(context.Background(), RecallRequest{
		Query: "我喜欢吃什么", Scope: ScopeFor("100", "p1"), PersonID: "p1", TopK: 10,
	})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("按人过滤应得 2 条，实际 %d: %+v", len(items), items)
	}
	for _, it := range items {
		if it.PersonID != "p1" {
			t.Fatalf("过滤失效，出现他人事实: %+v", it)
		}
	}

	items, err = m.Recall(context.Background(), RecallRequest{
		Query: "大家在聊什么", Scope: ScopeFor("100", "p1"), TopK: 10,
	})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("不按人过滤应得本群 3 条，实际 %d", len(items))
	}
	if items[0].Score < items[len(items)-1].Score {
		t.Fatalf("结果未按分数降序: %+v", items)
	}
}

func TestRecallDropsCrossScopeEvidence(t *testing.T) {
	m := openTestMemory(t, nil)
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'200','p1')`)
	now := time.Now().UnixMilli()
	// 来源消息属于 group:200，却写在 group:100 → 读侧必须丢掉。
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from)
		VALUES ('p1','group:100','喜欢_食物','火锅','[1]',0.9,?)`, now)

	items, err := m.Recall(context.Background(), RecallRequest{Scope: ScopeFor("100", "p1")})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("跨群证据应被过滤，实际 %+v", items)
	}
}

func TestBuildInjectionSkipsGreeting(t *testing.T) {
	m := openTestMemory(t, nil)
	inj, err := m.BuildInjection(context.Background(), InjectionRequest{
		SessionID: "s1", Query: "哈哈", Scope: ScopeFor("100", "p1"), PersonID: "p1",
	})
	if err != nil {
		t.Fatalf("BuildInjection 失败: %v", err)
	}
	if !inj.Skipped || inj.SkipReason != skipNoTrigger || inj.Text != "" {
		t.Fatalf("问候语不应触发注入: %+v", inj)
	}
}

func TestBuildInjectionBudget(t *testing.T) {
	m := openTestMemory(t, func(c *Config) {
		c.Inject.MaxFacts = 1
	})
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from) VALUES
		('p1','group:100','喜欢_食物','火锅','[1]',0.9,?),
		('p1','group:100','职业','学生','[1]',0.6,?)`, now, now)

	inj, err := m.BuildInjection(context.Background(), InjectionRequest{
		SessionID: "s1", Query: "你还记得上次我们说的火锅约定吗",
		Scope: ScopeFor("100", "p1"), PersonID: "p1",
	})
	if err != nil {
		t.Fatalf("BuildInjection 失败: %v", err)
	}
	if inj.Skipped || inj.Text == "" {
		t.Fatalf("应触发注入: %+v", inj)
	}
	if len(inj.ItemIDs) != 1 {
		t.Fatalf("MaxFacts=1 应只注入 1 条，实际 %d", len(inj.ItemIDs))
	}
}

func TestBuildInjectionDedupe(t *testing.T) {
	m := openTestMemory(t, func(c *Config) {
		c.Inject.MaxFacts = 1
	})
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from)
		VALUES ('p1','group:100','喜欢_食物','火锅','[1]',0.9,?)`, now)

	req := InjectionRequest{
		SessionID: "s1", Query: "你还记得上次我们说的火锅约定吗",
		Scope: ScopeFor("100", "p1"), PersonID: "p1",
	}
	if inj, err := m.BuildInjection(context.Background(), req); err != nil || inj.Skipped {
		t.Fatalf("首轮应注入: %+v err=%v", inj, err)
	}

	inj, err := m.BuildInjection(context.Background(), req)
	if err != nil {
		t.Fatalf("BuildInjection 失败: %v", err)
	}
	if !inj.Skipped || inj.SkipReason != skipDedupe {
		t.Fatalf("3 轮内不应重复注入: %+v", inj)
	}
}

func TestRecallSemanticPrimary(t *testing.T) {
	emb := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, emb)

	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from,embedding)
		VALUES ('p1','group:100','喜欢_食物','火锅','p1','[1]',0.9,?,?),
		       ('p1','group:100','职业','学生','p1','[1]',0.9,?,?)`, now, encodeVector([]float32{1, 0, 0, 0}), now, encodeVector([]float32{0, 1, 0, 0}))
	m.indexFacts.insert(1, []float32{1, 0, 0, 0})
	m.indexFacts.insert(2, []float32{0, 1, 0, 0})

	items, err := m.Recall(context.Background(), RecallRequest{
		Query: "我喜欢吃什么", Scope: ScopeFor("100", "p1"), PersonID: "p1", TopK: 5,
	})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 1 || items[0].MatchedBy != "semantic" || !strings.Contains(items[0].Text, "火锅") {
		t.Fatalf("语义主路径应只命中火锅: %+v", items)
	}
	if emb.calls != 1 {
		t.Fatalf("同一查询只应嵌入一次，实际 %d", emb.calls)
	}
}

// 不触发注入时必须零 token、零候选，并且完全不调用嵌入。
func TestBuildInjectionNoTriggerProducesNoToken(t *testing.T) {
	emb := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, emb)

	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from,embedding)
		VALUES ('p1','group:100','喜欢_食物','火锅','[1]',0.9,?,?)`, now, encodeVector([]float32{1, 0, 0, 0}))
	m.indexFacts.insert(1, []float32{1, 0, 0, 0})

	for i, q := range []string{"", "哈哈", "好的", "嗯嗯"} {
		inj, err := m.BuildInjection(context.Background(), InjectionRequest{
			SessionID: "no-trigger-" + string(rune('a'+i)),
			Query:     q,
			Scope:     ScopeFor("100", "p1"),
			PersonID:  "p1",
		})
		if err != nil {
			t.Fatalf("BuildInjection(%q) 失败: %v", q, err)
		}
		if inj.Text != "" || len(inj.ItemIDs) != 0 {
			t.Fatalf("不触发时不应产生 token: %+v", inj)
		}
		if !inj.Skipped || inj.SkipReason != skipNoTrigger {
			t.Fatalf("应记录 no_trigger: %+v", inj)
		}
	}
	if emb.calls != 0 {
		t.Fatalf("不触发时不应调用嵌入，实际 %d 次", emb.calls)
	}
}

// 触发后走语义召回，产出带【记忆】前缀的块。
func TestBuildInjectionTriggeredSemantic(t *testing.T) {
	emb := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, emb)

	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from,embedding)
		VALUES ('p1','group:100','喜欢_食物','火锅','p1','[1]',0.9,?,?)`, now, encodeVector([]float32{1, 0, 0, 0}))
	m.indexFacts.insert(1, []float32{1, 0, 0, 0})

	inj, err := m.BuildInjection(context.Background(), InjectionRequest{
		SessionID: "trigger-semantic",
		Query:     "你还记得上次我们说的火锅约定吗",
		Scope:     ScopeFor("100", "p1"),
		PersonID:  "p1",
	})
	if err != nil {
		t.Fatalf("BuildInjection 失败: %v", err)
	}
	if inj.Skipped || inj.Text == "" || len(inj.ItemIDs) == 0 {
		t.Fatalf("应触发并注入: %+v", inj)
	}
	if !strings.Contains(inj.Text, "【记忆参考") || !strings.Contains(inj.Text, "火锅") {
		t.Fatalf("注入块格式不符: %q", inj.Text)
	}
	if n, max := len([]rune(inj.Text)), DefaultConfig().Inject.MaxChars; n > max {
		t.Fatalf("注入块超过预算: %d > %d", n, max)
	}
}

func TestIngestEnqueuesPersistedMessages(t *testing.T) {
	m := openTestMemory(t, nil)
	scope := ScopeFor("100", "p1")
	err := m.Ingest(context.Background(), []Message{
		{ID: 1, Scope: scope},
		{ID: 2, Scope: scope},
		{ID: 0, Scope: scope}, // 未落库，应跳过
	})
	if err != nil {
		t.Fatalf("Ingest 失败: %v", err)
	}
	if err := m.Ingest(context.Background(), []Message{{ID: 1, Scope: scope}}); err != nil {
		t.Fatalf("重复 Ingest 失败: %v", err)
	}

	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_ingest_pending`).Scan(&n); err != nil {
		t.Fatalf("统计入队失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("应入队 2 条（重复忽略），实际 %d", n)
	}
}

func TestCanonicalFactKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"stable_facts_擅长_{主题}", "擅长_主题", true},
		{"identity.生日", "生日", true},
		{"居住情况", "所在地", true},
		{"讨厌_{颜色淡}", "讨厌_颜色淡", true},
		{"撒娇语气", "撒娇语气", true},
	}
	for _, c := range cases {
		got, ok := canonicalFactKey(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("canonicalFactKey(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestSummarySimilarity(t *testing.T) {
	a := "语瞳画图时接口报401，判断令牌过期准备换新令牌重试"
	b := "语瞳画图时接口报401令牌过期，打算换令牌再试"
	if got := summarySimilarity(a, b); got < episodeMergeSimilarity {
		t.Fatalf("同一件事应判近似重复，实际 %.2f", got)
	}
	if got := summarySimilarity(a, "钛宇-月华分享39个分镜脚本"); got >= episodeMergeSimilarity {
		t.Fatalf("不同事件不应判重复，实际 %.2f", got)
	}
}

func TestCleanupLegacyDryRun(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from) VALUES
		('p1','group:100','stable_facts_昵称','阿红',0.9,?),
		('p1','group:100','昵称','小红',0.5,?)`, now, now)

	report, err := m.CleanupLegacy(context.Background(), CleanupOptions{DryRun: true})
	if err != nil {
		t.Fatalf("CleanupLegacy 失败: %v", err)
	}
	if report.Canonicalized == 0 {
		t.Fatalf("应报告需要规范化的键: %+v", report)
	}
	var live int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL`).Scan(&live); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if live != 2 {
		t.Fatalf("预演不应改库，live=%d", live)
	}
}

func TestDisplayFactKey(t *testing.T) {
	cases := map[string]string{
		"stable_facts_擅长_{主题}": "擅长_主题",
		"recent.近期计划_{剪发}":     "近期计划_剪发",
		"relationship_称呼":      "称呼",
		"身份_签名":                "签名",
		"习惯:工具借鉴":              "习惯：工具借鉴",
	}
	for in, want := range cases {
		if got := displayFactKey(in); got != want {
			t.Errorf("displayFactKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// 画像按展示键去重，并限制同一键最多 3 条。
func TestProfileDedupesAndCapsKeys(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	values := []string{"喜欢猫", "喜欢狗", "喜欢鱼", "喜欢鸟", "喜欢兔子"}
	for i, v := range values {
		mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from)
			VALUES ('p1','group:100','喜欢_食物',?,0.9,?)`, v, now+int64(i))
	}
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from)
		VALUES ('p1','group:100','stable_facts_昵称','阿红',0.9,?)`, now)

	text, err := m.ProfileCard(context.Background(), "p1", 60)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	if strings.Count(text, "喜欢_食物：") > 3 {
		t.Fatalf("同一键应最多 3 条，实际:\n%s", text)
	}
	if !strings.Contains(text, "昵称：阿红") || strings.Contains(text, "stable_facts_") {
		t.Fatalf("画像应使用展示键，实际:\n%s", text)
	}
	if len([]rune(text)) > profileMaxChars {
		t.Fatalf("画像超过 %d 字: %d", profileMaxChars, len([]rune(text)))
	}
}

// 泛键是“这句话本身”，只进账本与召回，不进画像。
func TestProfileExcludesGenericKeys(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from) VALUES
		('p1','group:100','陈述','内存满了',0.9,?),
		('p1','group:100','观点','我觉得这样不好',0.9,?),
		('p1','group:100','习惯','晚睡',0.9,?),
		('p1','group:100','年龄','25',0.9,?)`, now, now, now, now)

	text, err := m.ProfileCard(context.Background(), "p1", 60)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	for _, bad := range []string{"内存满了", "我觉得这样不好", "晚睡"} {
		if strings.Contains(text, bad) {
			t.Fatalf("泛键不应进画像，实际:\n%s", text)
		}
	}
	if !strings.Contains(text, "年龄：25") {
		t.Fatalf("稳定槽位应保留，实际:\n%s", text)
	}
}

// 只有明确问原话/聊天记录时才开原文通道。
func TestWantsRawRecall(t *testing.T) {
	for _, q := range []string{"我上次原话怎么说的", "翻一下聊天记录", "你之前那句是什么"} {
		if !wantsRawRecall(q) {
			t.Fatalf("%q 应允许原话", q)
		}
	}
	for _, q := range []string{"今天天气怎么样", "我喜欢吃什么", "你还记得我吗"} {
		if wantsRawRecall(q) {
			t.Fatalf("%q 不应取原话", q)
		}
	}
}

// 注入时间用相对说法，模型才说得像“记得”。
func TestFormatRelativeDate(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.Local)
	cases := []struct {
		offset time.Duration
		want   string
	}{
		{0, "今天"},
		{-24 * time.Hour, "昨天"},
		{-48 * time.Hour, "前天"},
		{-5 * 24 * time.Hour, "5天前"},
	}
	for _, c := range cases {
		if got := formatRelativeDate(now.Add(c.offset).UnixMilli()); got != c.want {
			t.Fatalf("%v 应显示 %q，实际 %q", c.offset, c.want, got)
		}
	}
}

// 排序叠加鲜活度与重要度：新经历压过旧经历，高置信事实压过低置信。
func TestApplyRankFavorsFreshAndImportant(t *testing.T) {
	now := time.Now()
	const day = 24 * time.Hour

	episodes := []RecallItem{
		{Kind: KindEpisode, Score: 0.8, Confidence: 0.9, EventTS: now.Add(-90 * day).UnixMilli(), RankTS: now.Add(-90 * day).UnixMilli()},
		{Kind: KindEpisode, Score: 0.8, Confidence: 0.5, EventTS: now.Add(-1 * day).UnixMilli(), RankTS: now.Add(-1 * day).UnixMilli()},
	}
	applyRank(episodes, now, 30)
	if episodes[1].Rank <= episodes[0].Rank {
		t.Fatalf("新经历应排在旧经历前: %+v", episodes)
	}

	facts := []RecallItem{
		{Kind: KindFact, Score: 0.8, Confidence: 0.9},
		{Kind: KindFact, Score: 0.8, Confidence: 0.3},
	}
	applyRank(facts, now, 30)
	if facts[0].Rank <= facts[1].Rank {
		t.Fatalf("高置信事实应排在前面: %+v", facts)
	}
}

// 跨群查询必须合并全部 scope，且每条带上来源 scope。
func TestRecallAllScopesMerges(t *testing.T) {
	m := openTestMemory(t, nil)
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id) VALUES (1,'100','p1'),(2,'200','p2')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from) VALUES
		('p1','group:100','喜欢_食物','火锅','[1]',0.9,?),
		('p2','group:200','喜欢_食物','烧烤','[2]',0.8,?)`, now, now)

	items, err := m.Recall(context.Background(), RecallRequest{
		Query: "喜欢吃什么", AllScopes: true, Kinds: []Kind{KindFact}, TopK: 10,
	})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("跨群应合并 2 条，实际 %d: %+v", len(items), items)
	}
	for _, it := range items {
		if it.ScopeID == "" {
			t.Fatalf("跨群结果必须带来源 scope: %+v", it)
		}
	}
}

// 画像优先 mem_profiles 投影；没有投影时用 live 事实拼装。
func TestProfileFallbackAndResolvePerson(t *testing.T) {
	m := openTestMemory(t, nil)
	mustExec(t, m, `INSERT INTO mem_members(scope_id,person_id,display_name,updated_at) VALUES ('group:100','p1','阿红',1)`)
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from)
		VALUES ('p1','group:100','喜欢_食物','火锅',0.9,1)`)

	id, err := m.ResolvePersonID(context.Background(), "阿红")
	if err != nil {
		t.Fatalf("ResolvePersonID 失败: %v", err)
	}
	if id != "p1" {
		t.Fatalf("昵称应解析到 p1，实际 %q", id)
	}

	text, err := m.ProfileCard(context.Background(), "p1", 5)
	if err != nil {
		t.Fatalf("Profile 失败: %v", err)
	}
	if !strings.Contains(text, "火锅") {
		t.Fatalf("无投影时应由事实拼装画像，实际 %q", text)
	}

	mustExec(t, m, `INSERT INTO mem_profiles(person_id,text,manual_edited,updated_at) VALUES ('p1','【画像】阿红',1,1)`)
	text, err = m.ProfileCard(context.Background(), "p1", 5)
	if err != nil {
		t.Fatalf("Profile 失败: %v", err)
	}
	if text != "【画像】阿红" {
		t.Fatalf("应优先使用 mem_profiles 投影，实际 %q", text)
	}
}

// 渲染：事实带人名，情景带来源与时间。
func TestRenderLines(t *testing.T) {
	m := openTestMemory(t, nil)
	mustExec(t, m, `INSERT INTO mem_members(scope_id,person_id,display_name,updated_at) VALUES ('group:100','p1','阿红',1)`)

	text, err := m.RenderLines(context.Background(), []RecallItem{
		{Kind: KindFact, PersonID: "p1", ScopeID: "group:100", Text: "喜欢_食物：火锅"},
		{Kind: KindEpisode, ScopeID: "group:100", Text: "一起吃了火锅", EventTS: time.Now().UnixMilli()},
	})
	if err != nil {
		t.Fatalf("RenderLines 失败: %v", err)
	}
	if !strings.Contains(text, "阿红：喜欢_食物：火锅") {
		t.Fatalf("事实行应带人名，实际 %q", text)
	}
	if !strings.Contains(text, "一起吃了火锅") || !strings.Contains(text, "[") {
		t.Fatalf("情景行应带来源与时间，实际 %q", text)
	}
}
