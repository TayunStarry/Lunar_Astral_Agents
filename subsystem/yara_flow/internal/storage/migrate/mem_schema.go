package migrate

import (
	"database/sql"
	"fmt"
	"strings"
)

// 记忆表结构（mem_*）。
// 迁移 058–069 用它建表/补列；运行期只由 internal/memory 读写这些表，
// 建表与补列逻辑集中在这里，避免 DDL 在多个包里各写一份。
// 设计约束：一条事实必须能回指原话；改口靠 valid_to 关闭旧值。
var memSchemaStmts = []string{
	`CREATE TABLE IF NOT EXISTS mem_facts (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  person_id      TEXT NOT NULL,
  scope_id       TEXT NOT NULL DEFAULT '',
  fact_key       TEXT NOT NULL,
  value_text     TEXT NOT NULL,
  value_note     TEXT NOT NULL DEFAULT '',
  speaker_id     TEXT NOT NULL,
  source_msg_ids TEXT NOT NULL DEFAULT '[]',
  confidence     REAL NOT NULL DEFAULT 0.5,
  sensitivity    TEXT NOT NULL DEFAULT '',
  valid_from     INTEGER NOT NULL,
  valid_to       INTEGER,
  invalidated_at INTEGER,
  close_reason   TEXT NOT NULL DEFAULT '',
  first_seen_ts  INTEGER NOT NULL,
  last_seen_ts   INTEGER NOT NULL,
  created_at     INTEGER NOT NULL,
  evidence_quote TEXT NOT NULL DEFAULT '',
  quote_start    INTEGER NOT NULL DEFAULT -1,
  quote_end      INTEGER NOT NULL DEFAULT -1,
  CHECK (valid_from > 0),
  CHECK (valid_to IS NULL OR valid_to >= valid_from)
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_facts_live_key
  ON mem_facts(person_id, scope_id, fact_key) WHERE valid_to IS NULL`,
	`CREATE TABLE IF NOT EXISTS mem_episodes (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  scope_id     TEXT NOT NULL,
  topic        TEXT NOT NULL,
  summary      TEXT NOT NULL,
  msg_ids      TEXT NOT NULL DEFAULT '[]',
  event_ts     INTEGER NOT NULL,
  last_seen_ts INTEGER NOT NULL,
  importance   REAL NOT NULL DEFAULT 0.5,
  strength     REAL NOT NULL DEFAULT 1.0,
  subject_role TEXT NOT NULL DEFAULT 'human',
  owner_person_id TEXT NOT NULL DEFAULT '',
  owner_role   TEXT NOT NULL DEFAULT '',
  start_ts     INTEGER NOT NULL DEFAULT 0,
  end_ts       INTEGER NOT NULL DEFAULT 0,
  msg_count    INTEGER NOT NULL DEFAULT 0,
  char_len     INTEGER NOT NULL DEFAULT 0,
  kind         TEXT NOT NULL DEFAULT '',
  title_src    TEXT NOT NULL DEFAULT '',
  embedding    BLOB,
  created_at   INTEGER NOT NULL,
  CHECK (json_valid(msg_ids))
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_episodes_scope
  ON mem_episodes(scope_id, event_ts DESC)`,
	`CREATE TABLE IF NOT EXISTS mem_profiles (
  person_id     TEXT PRIMARY KEY,
  text          TEXT NOT NULL,
  fact_ids      TEXT NOT NULL DEFAULT '[]',
  version       INTEGER NOT NULL DEFAULT 1,
  manual_edited INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL,
  CHECK (json_valid(fact_ids))
)`,
	`CREATE TABLE IF NOT EXISTS mem_state (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL
)`,
	// 审核驳回台账：每条被拒候选都留原因码，便于统计「哪类错误最多」。
	`CREATE TABLE IF NOT EXISTS mem_rejects (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  person_id      TEXT NOT NULL DEFAULT '',
  scope_id       TEXT NOT NULL DEFAULT '',
  fact_key       TEXT NOT NULL DEFAULT '',
  value_text     TEXT NOT NULL DEFAULT '',
  source_msg_ids TEXT NOT NULL DEFAULT '[]',
  stage          TEXT NOT NULL DEFAULT 'rule',
  gate           TEXT NOT NULL DEFAULT '',
  batch_id       INTEGER NOT NULL DEFAULT 0,
  reason_code    TEXT NOT NULL,
  reason_detail  TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_rejects_reason ON mem_rejects(reason_code, created_at DESC)`,
	// 成员表：只做最小归属。scope 内每个发送者一行，role=human/bot/system。
	// role_source=manual 表示本机人工标注（来自 data/mem_members_local.json），auto 表示系统推导。
	`CREATE TABLE IF NOT EXISTS mem_members (
  scope_id     TEXT NOT NULL DEFAULT '',
  person_id    TEXT NOT NULL CHECK (length(trim(person_id)) > 0),
  display_name TEXT NOT NULL DEFAULT '',
  role         TEXT NOT NULL DEFAULT 'human' CHECK (role IN ('human','bot','system')),
  role_source  TEXT NOT NULL DEFAULT 'auto' CHECK (role_source IN ('auto','manual')),
  updated_at   INTEGER NOT NULL,
  PRIMARY KEY(scope_id, person_id)
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_members_person ON mem_members(person_id)`,
	// 每个批次的产出流水：0 产出的批次也要落一行 reason_code=no_output。
	`CREATE TABLE IF NOT EXISTS mem_yield (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  day             TEXT NOT NULL,
  session         TEXT NOT NULL DEFAULT '',
  batch_start_msg INTEGER NOT NULL DEFAULT 0,
  batch_end_msg   INTEGER NOT NULL DEFAULT 0,
  processed       INTEGER NOT NULL DEFAULT 0,
  prompt_msgs     INTEGER NOT NULL DEFAULT 0,
  facts_candidate INTEGER NOT NULL DEFAULT 0,
  facts_written   INTEGER NOT NULL DEFAULT 0,
  facts_duplicate INTEGER NOT NULL DEFAULT 0,
  fact_omitted    INTEGER NOT NULL DEFAULT 0,
  fact_auto_keep  INTEGER NOT NULL DEFAULT 0,
  referent_ambiguous INTEGER NOT NULL DEFAULT 0,
  referent_external  INTEGER NOT NULL DEFAULT 0,
  rejects         INTEGER NOT NULL DEFAULT 0,
  episodes        INTEGER NOT NULL DEFAULT 0,
  llm_calls       INTEGER NOT NULL DEFAULT 0,
  llm_failures    INTEGER NOT NULL DEFAULT 0,
  reason_code     TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_yield_day ON mem_yield(day, session)`,

	// 群外人物实体：只记录「谁这么叫他 / 在哪条消息 / 原文怎么写」，带证据可反查。
	// 不写 mem_members、不写 mem_profiles；entity_id 是稳定哈希，同一 scope 同一称谓永远同一 id。
	`CREATE TABLE IF NOT EXISTS mem_entities (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  scope_id         TEXT NOT NULL,
  entity_id        TEXT NOT NULL,
  name             TEXT NOT NULL,
  name_raw         TEXT NOT NULL DEFAULT '',
  first_msg_id     INTEGER NOT NULL DEFAULT 0,
  first_speaker_id TEXT NOT NULL DEFAULT '',
  msg_ids          TEXT NOT NULL DEFAULT '[]',
  speaker_ids      TEXT NOT NULL DEFAULT '[]',
  evidence_quote   TEXT NOT NULL DEFAULT '',
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  UNIQUE(scope_id, entity_id),
  CHECK (json_valid(msg_ids)),
  CHECK (json_valid(speaker_ids))
)`,
	`CREATE INDEX IF NOT EXISTS ix_mem_entities_name ON mem_entities(scope_id, name)`,

	// ── 老表补约束：SQLite 不支持给已有表 ADD CHECK，只能用触发器把同样的规则挂上去。 ──
	// 新库由上面的 CREATE TABLE ... CHECK 直接拦住；这里保证「已经在跑的老库」同样生效。
	`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_times_ins BEFORE INSERT ON mem_facts
  WHEN NEW.valid_from <= 0 OR (NEW.valid_to IS NOT NULL AND NEW.valid_to < NEW.valid_from)
  BEGIN SELECT RAISE(ABORT, 'mem_facts 生命周期区间非法'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_times_upd BEFORE UPDATE OF valid_from, valid_to ON mem_facts
  WHEN NEW.valid_from <= 0 OR (NEW.valid_to IS NOT NULL AND NEW.valid_to < NEW.valid_from)
  BEGIN SELECT RAISE(ABORT, 'mem_facts 生命周期区间非法'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_msgjson_ins BEFORE INSERT ON mem_facts
  WHEN NOT json_valid(NEW.source_msg_ids) OR (json_valid(NEW.source_msg_ids) AND json_array_length(NEW.source_msg_ids) = 0)
  BEGIN SELECT RAISE(ABORT, 'mem_facts.source_msg_ids 必须是合法非空 JSON 数组'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_msgjson_upd BEFORE UPDATE OF source_msg_ids ON mem_facts
  WHEN NOT json_valid(NEW.source_msg_ids) OR (json_valid(NEW.source_msg_ids) AND json_array_length(NEW.source_msg_ids) = 0)
  BEGIN SELECT RAISE(ABORT, 'mem_facts.source_msg_ids 必须是合法非空 JSON 数组'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_episodes_msgjson_ins BEFORE INSERT ON mem_episodes
  WHEN NOT json_valid(NEW.msg_ids)
  BEGIN SELECT RAISE(ABORT, 'mem_episodes.msg_ids 必须是合法 JSON 数组'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_episodes_msgjson_upd BEFORE UPDATE OF msg_ids ON mem_episodes
  WHEN NOT json_valid(NEW.msg_ids)
  BEGIN SELECT RAISE(ABORT, 'mem_episodes.msg_ids 必须是合法 JSON 数组'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_members_check_ins BEFORE INSERT ON mem_members
  WHEN length(trim(NEW.person_id)) = 0 OR NEW.role NOT IN ('human','bot','system')
    OR NEW.role_source NOT IN ('auto','manual')
  BEGIN SELECT RAISE(ABORT, 'mem_members 校验失败：person_id 非空，role/role_source 必须在枚举内'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_members_check_upd BEFORE UPDATE ON mem_members
  WHEN length(trim(NEW.person_id)) = 0 OR NEW.role NOT IN ('human','bot','system')
    OR NEW.role_source NOT IN ('auto','manual')
  BEGIN SELECT RAISE(ABORT, 'mem_members 校验失败：person_id 非空，role/role_source 必须在枚举内'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_profiles_factref_ins BEFORE INSERT ON mem_profiles
  WHEN NOT json_valid(NEW.fact_ids) OR (json_valid(NEW.fact_ids) AND EXISTS (
    SELECT 1 FROM json_each(NEW.fact_ids) j
    WHERE NOT EXISTS (SELECT 1 FROM mem_facts f WHERE f.id = CAST(j.value AS INTEGER)))
  )
  BEGIN SELECT RAISE(ABORT, 'mem_profiles.fact_ids 指向不存在的事实'); END`,
	`CREATE TRIGGER IF NOT EXISTS trg_mem_profiles_factref_upd BEFORE UPDATE OF fact_ids ON mem_profiles
  WHEN NOT json_valid(NEW.fact_ids) OR (json_valid(NEW.fact_ids) AND EXISTS (
    SELECT 1 FROM json_each(NEW.fact_ids) j
    WHERE NOT EXISTS (SELECT 1 FROM mem_facts f WHERE f.id = CAST(j.value AS INTEGER)))
  )
  BEGIN SELECT RAISE(ABORT, 'mem_profiles.fact_ids 指向不存在的事实'); END`,
}

// execer 供迁移事务统一执行 DDL。
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// alterColumn 给已存在的老表补列；重复列视为已补过，不报错。
func alterColumn(e execer, table, column, def string) error {
	_, err := e.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, def))
	if err != nil && !strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("补充 %s.%s 失败: %w", table, column, err)
	}
	return nil
}

// queryer 让迁移事务探测表是否存在。
type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

// tableExists 判断表是否存在；不存在时静默返回 false。
func tableExists(q queryer, name string) bool {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// applyMessagesRefTriggers 只在 messages 表存在时挂「来源消息必须存在」触发器。
// 独立测试库没有 messages 表，此时不挂，避免把测试库的写入路径打死。
func applyMessagesRefTriggers(e execer, q queryer) error {
	if !tableExists(q, "messages") {
		return nil
	}
	for _, stmt := range messagesRefTriggerStmts() {
		if _, err := e.Exec(stmt); err != nil {
			return fmt.Errorf("补来源回指触发器失败: %w", err)
		}
	}
	return nil
}

// messagesRefTriggerStmts 来源消息必须真实存在于 messages；json 无效时 json_each 直接报错，同样拒绝写入。
func messagesRefTriggerStmts() []string {
	return []string{
		`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_msgref_ins BEFORE INSERT ON mem_facts
  WHEN EXISTS (SELECT 1 FROM json_each(NEW.source_msg_ids) j
               WHERE CAST(j.value AS INTEGER) <> 0
                 AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = CAST(j.value AS INTEGER)))
  BEGIN SELECT RAISE(ABORT, 'mem_facts.source_msg_ids 指向不存在的消息'); END`,
		`CREATE TRIGGER IF NOT EXISTS trg_mem_facts_msgref_upd BEFORE UPDATE OF source_msg_ids ON mem_facts
  WHEN EXISTS (SELECT 1 FROM json_each(NEW.source_msg_ids) j
               WHERE CAST(j.value AS INTEGER) <> 0
                 AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = CAST(j.value AS INTEGER)))
  BEGIN SELECT RAISE(ABORT, 'mem_facts.source_msg_ids 指向不存在的消息'); END`,
		`CREATE TRIGGER IF NOT EXISTS trg_mem_episodes_msgref_ins BEFORE INSERT ON mem_episodes
  WHEN EXISTS (SELECT 1 FROM json_each(NEW.msg_ids) j
               WHERE CAST(j.value AS INTEGER) <> 0
                 AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = CAST(j.value AS INTEGER)))
  BEGIN SELECT RAISE(ABORT, 'mem_episodes.msg_ids 指向不存在的消息'); END`,
		`CREATE TRIGGER IF NOT EXISTS trg_mem_episodes_msgref_upd BEFORE UPDATE OF msg_ids ON mem_episodes
  WHEN EXISTS (SELECT 1 FROM json_each(NEW.msg_ids) j
               WHERE CAST(j.value AS INTEGER) <> 0
                 AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = CAST(j.value AS INTEGER)))
  BEGIN SELECT RAISE(ABORT, 'mem_episodes.msg_ids 指向不存在的消息'); END`,
	}
}

// ── 062 / 063 增量列（幂等） ──

// applyMemEpisodeTimeSchema 062：给 mem_episodes 补时间窗与规模列，并建时间索引。
// 时间列默认 0 表示存量行没有可用的原文时间范围，读侧不能把 0 当成 1970 年。
func applyMemEpisodeTimeSchema(tx *sql.Tx) error {
	for _, c := range []struct{ name, def string }{
		{"start_ts", "INTEGER NOT NULL DEFAULT 0"},
		{"end_ts", "INTEGER NOT NULL DEFAULT 0"},
		{"msg_count", "INTEGER NOT NULL DEFAULT 0"},
		{"char_len", "INTEGER NOT NULL DEFAULT 0"},
		{"kind", "TEXT NOT NULL DEFAULT ''"},
		{"title_src", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := alterColumn(tx, "mem_episodes", c.name, c.def); err != nil {
			return err
		}
	}
	// 索引必须在列补完之后建：老库先跑建表语句时列还不存在。
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_mem_episodes_time ON mem_episodes(scope_id, start_ts)`)
	return err
}

// applyMemFactHistorySchema 063：给 mem_facts 补失效审计列，并建历史索引。
// invalidated_at 是「系统记录失效」的时间；存量 closed 行没有这一列值，读侧只能表述为「系统记录于 valid_to」。
func applyMemFactHistorySchema(tx *sql.Tx) error {
	for _, c := range []struct{ name, def string }{
		{"invalidated_at", "INTEGER"},
		{"close_reason", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := alterColumn(tx, "mem_facts", c.name, c.def); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_mem_facts_history ON mem_facts(person_id, scope_id, valid_from DESC)`)
	return err
}

// ── 068/079 旧事实索引清理 ──

// dropLegacyFactIndexes 删除旧的“单值键 live 唯一索引”。
// 单值/多值现在由 claim 的 cardinality 决定，旧索引会把多值写法误拦，必须移除。
func dropLegacyFactIndexes(tx *sql.Tx) error {
	for _, idx := range []string{"ux_mem_facts_single_live", "ux_mem_facts_live"} {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			return fmt.Errorf("删除旧事实索引 %s 失败: %w", idx, err)
		}
	}
	return nil
}

// ── 069 mem_yield 指称统计列补丁 ──

// applyMemYieldReferentColumns 069：给 mem_yield 补 referent_ambiguous / referent_external。
// 迁移 61 之后新增的列不会随建表语句自动补到旧库，这里逐列幂等补齐（已存在则跳过）。
func applyMemYieldReferentColumns(tx *sql.Tx) error {
	if !tableExists(tx, "mem_yield") {
		return nil
	}
	if err := alterColumn(tx, "mem_yield", "referent_ambiguous", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return alterColumn(tx, "mem_yield", "referent_external", "INTEGER NOT NULL DEFAULT 0")
}

// ── 068 群外实体表 ──

// applyMemEntitiesSchema 068：新建 mem_entities，记录「谁把谁叫什么」及其原文证据。
// 幂等：表/索引存在就跳过；只建表，不改任何成员/事实结构。
func applyMemEntitiesSchema(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS mem_entities (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  scope_id         TEXT NOT NULL,
  entity_id        TEXT NOT NULL,
  name             TEXT NOT NULL,
  name_raw         TEXT NOT NULL DEFAULT '',
  first_msg_id     INTEGER NOT NULL DEFAULT 0,
  first_speaker_id TEXT NOT NULL DEFAULT '',
  msg_ids          TEXT NOT NULL DEFAULT '[]',
  speaker_ids      TEXT NOT NULL DEFAULT '[]',
  evidence_quote   TEXT NOT NULL DEFAULT '',
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  UNIQUE(scope_id, entity_id),
  CHECK (json_valid(msg_ids)),
  CHECK (json_valid(speaker_ids))
)`); err != nil {
		return fmt.Errorf("创建 mem_entities 失败: %w", err)
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_mem_entities_name ON mem_entities(scope_id, name)`)
	return err
}

// ── 064 异步抽取积压表 ──

// applyMemIngestPendingSchema 064：新建 mem_ingest_pending，抽取入队前先落盘。
// 队列满或进程重启后从这里重投；attempts 记录失败次数，达到上限后标记放弃但保留行，便于审计「漏了多少」。
func applyMemIngestPendingSchema(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS mem_ingest_pending (
  msg_id         INTEGER PRIMARY KEY,
  created_at     INTEGER NOT NULL,
  reason         TEXT NOT NULL DEFAULT '',
  attempts       INTEGER NOT NULL DEFAULT 0,
  abandoned_at   INTEGER,
  abandon_reason TEXT NOT NULL DEFAULT ''
)`); err != nil {
		return fmt.Errorf("创建 mem_ingest_pending 失败: %w", err)
	}
	// 已建过旧版表的库补列（幂等）。
	for _, c := range []struct{ name, def string }{
		{"attempts", "INTEGER NOT NULL DEFAULT 0"},
		{"abandoned_at", "INTEGER"},
		{"abandon_reason", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := alterColumn(tx, "mem_ingest_pending", c.name, c.def); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_mem_ingest_pending_time ON mem_ingest_pending(created_at)`)
	return err
}

// applyMemSchema 在迁移事务里建表并补齐缺列（058/059/061 共用，幂等）。
func applyMemSchema(tx *sql.Tx) error {
	for _, stmt := range memSchemaStmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("创建记忆表失败: %w", err)
		}
	}
	for _, c := range []struct{ table, name, def string }{
		{"mem_facts", "sensitivity", "TEXT NOT NULL DEFAULT ''"},
		{"mem_facts", "subject_role", "TEXT NOT NULL DEFAULT 'human'"},
		{"mem_facts", "value_note", "TEXT NOT NULL DEFAULT ''"},
		{"mem_rejects", "gate", "TEXT NOT NULL DEFAULT ''"},
		{"mem_rejects", "batch_id", "INTEGER NOT NULL DEFAULT 0"},
		{"mem_episodes", "subject_role", "TEXT NOT NULL DEFAULT 'human'"},
		{"mem_episodes", "owner_person_id", "TEXT NOT NULL DEFAULT ''"},
		{"mem_episodes", "owner_role", "TEXT NOT NULL DEFAULT ''"},
		{"mem_yield", "fact_omitted", "INTEGER NOT NULL DEFAULT 0"},
		{"mem_yield", "fact_auto_keep", "INTEGER NOT NULL DEFAULT 0"},
		{"mem_facts", "evidence_quote", "TEXT NOT NULL DEFAULT ''"},
		{"mem_facts", "quote_start", "INTEGER NOT NULL DEFAULT -1"},
		{"mem_facts", "quote_end", "INTEGER NOT NULL DEFAULT -1"},
	} {
		if err := alterColumn(tx, c.table, c.name, c.def); err != nil {
			return err
		}
	}
	// 062 / 063：时间窗列与失效审计列必须在建索引之前补齐。
	if err := applyMemEpisodeTimeSchema(tx); err != nil {
		return err
	}
	if err := applyMemFactHistorySchema(tx); err != nil {
		return err
	}
	// 064：抽取积压表。
	if err := applyMemIngestPendingSchema(tx); err != nil {
		return err
	}
	// 065/079：移除旧的单值键唯一索引，避免误拦多值事实。
	if err := dropLegacyFactIndexes(tx); err != nil {
		return err
	}
	if err := applyMessagesRefTriggers(tx, tx); err != nil {
		return err
	}
	return nil
}
