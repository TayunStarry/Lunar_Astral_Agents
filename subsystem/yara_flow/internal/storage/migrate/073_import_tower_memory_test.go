package migrate

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// TestMigration073And074ImportTowerMemory 覆盖 P6 的数据搬迁：
//   - 073 把旧塔三张表按作用域/单值键规则导入 mem_*，并内置对账；
//   - 重复执行 073 不新增行；
//   - 074 在 073 通过后删除旧表。
func TestMigration073And074ImportTowerMemory(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "mig073.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 先建到最新版本（含 mem_* 触发器），再手工造旧塔现场，模拟升级库。
	if err := Migrate(db); err != nil {
		t.Fatalf("初始化全量表失败: %v", err)
	}
	createLegacyTowerFixture(t, db)

	if err := runMigrationUp(t, db, 73); err != nil {
		t.Fatalf("迁移 073 失败: %v", err)
	}

	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("查询失败: %v (sql=%s)", err, query)
		}
		return n
	}

	// 4 条事实全部落库：c1/c2 同键取最新，c1 转历史；c4 作为已关闭历史导入。
	if got := count(`SELECT COUNT(*) FROM mem_facts`); got != 4 {
		t.Fatalf("mem_facts 行数=%d，期望 4", got)
	}
	if got := count(`SELECT COUNT(*) FROM mem_facts
		WHERE person_id='p1' AND scope_id='private:p1' AND fact_key='姓名' AND valid_to IS NULL`); got != 1 {
		t.Fatalf("p1 姓名 live 行数=%d，期望 1（单值键只留最新）", got)
	}
	var liveName string
	if err := db.QueryRow(`SELECT value_text FROM mem_facts
		WHERE person_id='p1' AND fact_key='姓名' AND valid_to IS NULL`).Scan(&liveName); err != nil {
		t.Fatalf("读取 live 姓名失败: %v", err)
	}
	if liveName != "李四" {
		t.Fatalf("live 姓名=%q，期望李四（最新）", liveName)
	}
	if got := count(`SELECT COUNT(*) FROM mem_facts
		WHERE person_id='p1' AND fact_key='姓名' AND value_text='张三'
		  AND valid_to IS NOT NULL AND close_reason='tower_import_superseded'`); got != 1 {
		t.Fatalf("张三历史行数=%d，期望 1", got)
	}
	if got := count(`SELECT COUNT(*) FROM mem_facts
		WHERE person_id='p2' AND value_text='工程师' AND close_reason='tower_import:superseded'`); got != 1 {
		t.Fatalf("superseded 历史导入行数=%d，期望 1", got)
	}
	// 证据消息不存在时退回哨兵 0，保证 source_msg_ids 非空合法。
	var srcJSON string
	if err := db.QueryRow(`SELECT source_msg_ids FROM mem_facts
		WHERE person_id='p1' AND fact_key='喜欢_食物'`).Scan(&srcJSON); err != nil {
		t.Fatalf("读取 source_msg_ids 失败: %v", err)
	}
	if strings.TrimSpace(srcJSON) != "[0]" {
		t.Fatalf("source_msg_ids=%q，期望 [0]", srcJSON)
	}

	// 情景：群聊进 group:12345，心灵自身经历进 private:local_self。
	if got := count(`SELECT COUNT(*) FROM mem_episodes`); got != 2 {
		t.Fatalf("mem_episodes 行数=%d，期望 2", got)
	}
	var psycheKind, psycheScope string
	if err := db.QueryRow(`SELECT kind, scope_id FROM mem_episodes WHERE summary='今天整理桌面'`).
		Scan(&psycheKind, &psycheScope); err != nil {
		t.Fatalf("读取心灵情景失败: %v", err)
	}
	if psycheKind != "psyche" || psycheScope != "private:local_self" {
		t.Fatalf("心灵情景 kind/scope=%q/%q，期望 psyche/private:local_self", psycheKind, psycheScope)
	}

	// 画像：旧快照文本为空时用 live 事实补，且 fact_ids 指向新主键。
	var profileText, factIDs string
	if err := db.QueryRow(`SELECT text, fact_ids FROM mem_profiles WHERE person_id='p1'`).
		Scan(&profileText, &factIDs); err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	if !strings.Contains(profileText, "姓名：李四") || !strings.Contains(profileText, "喜欢_食物：火锅") {
		t.Fatalf("画像文本未包含 live 事实: %q", profileText)
	}
	if strings.Contains(profileText, "张三") {
		t.Fatalf("画像文本不应包含被覆盖的旧值: %q", profileText)
	}
	var factCount int
	if err := db.QueryRow(`SELECT json_array_length(fact_ids) FROM mem_profiles WHERE person_id='p1'`).
		Scan(&factCount); err != nil {
		t.Fatalf("读取画像 fact_ids 失败: %v", err)
	}
	if factCount != 3 {
		t.Fatalf("画像 fact_ids 长度=%d，期望 3（旧 claim 全部映射到新事实）", factCount)
	}

	t.Logf("对账：旧 fact_claims=%d → mem_facts=%d；tower_episodes=%d → mem_episodes=%d；profile_snapshots=%d → mem_profiles=%d",
		count(`SELECT COUNT(*) FROM fact_claims`), count(`SELECT COUNT(*) FROM mem_facts`),
		count(`SELECT COUNT(*) FROM tower_episodes`), count(`SELECT COUNT(*) FROM mem_episodes`),
		count(`SELECT COUNT(*) FROM profile_snapshots`), count(`SELECT COUNT(*) FROM mem_profiles`))
	t.Logf("对账抽样：姓名 张三→历史关闭 / 李四→live；喜欢_食物 火锅→live；职业 工程师→历史；画像=%q fact_ids=%s",
		profileText, factIDs)

	// 重复执行 073：行数不变（可重复执行）。
	if err := runMigrationUp(t, db, 73); err != nil {
		t.Fatalf("重复执行 073 失败: %v", err)
	}
	if got := count(`SELECT COUNT(*) FROM mem_facts`); got != 4 {
		t.Fatalf("重复执行后 mem_facts 行数=%d，期望 4", got)
	}
	if got := count(`SELECT COUNT(*) FROM mem_episodes`); got != 2 {
		t.Fatalf("重复执行后 mem_episodes 行数=%d，期望 2", got)
	}
	if got := count(`SELECT COUNT(*) FROM mem_profiles`); got != 1 {
		t.Fatalf("重复执行后 mem_profiles 行数=%d，期望 1", got)
	}

	// 074：旧表删除。
	if err := runMigrationUp(t, db, 74); err != nil {
		t.Fatalf("迁移 074 失败: %v", err)
	}
	for _, name := range []string{"fact_claims", "fact_evidence", "fact_transitions",
		"profile_snapshots", "tower_episodes", "tower_meta", "distill_cursor"} {
		if got := count(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name); got != 0 {
			t.Fatalf("074 后旧表 %s 仍存在", name)
		}
	}
}

// TestMigration073SkipsEmptyLegacyKey 空键/空值行导入时跳过，对账也必须跳过而不是误判失败。
func TestMigration073SkipsEmptyLegacyKey(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "mig073-abort.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := Migrate(db); err != nil {
		t.Fatalf("初始化全量表失败: %v", err)
	}

	for _, q := range []string{
		`CREATE TABLE fact_claims (claim_id TEXT PRIMARY KEY, scope_type TEXT NOT NULL, scope_id TEXT NOT NULL,
			fact_key TEXT NOT NULL, value_text TEXT NOT NULL, value_normalized TEXT NOT NULL,
			cardinality TEXT NOT NULL DEFAULT 'set', stability TEXT NOT NULL DEFAULT 'stable',
			profile_section TEXT NOT NULL DEFAULT 'stable_facts', authority TEXT NOT NULL DEFAULT 'direct_user',
			status TEXT NOT NULL DEFAULT 'active', conflict_group TEXT NOT NULL DEFAULT '',
			confidence REAL NOT NULL DEFAULT 0.5, valid_from TEXT, valid_to TEXT,
			first_observed_at TEXT NOT NULL, last_confirmed_at TEXT NOT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		// 空键行会被导入阶段跳过，对账也必须跳过它，不能因此中止。
		`INSERT INTO fact_claims VALUES ('c-empty','person','p1','','空键',
			'','set','stable','stable_facts','direct_user','active','',0.5,'','',
			'2026-01-01 00:00:00','2026-01-01 00:00:00','2026-01-01 00:00:00','2026-01-01 00:00:00')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("准备夹具失败: %v", err)
		}
	}
	if err := runMigrationUp(t, db, 73); err != nil {
		t.Fatalf("只有空键行时 073 不应失败: %v", err)
	}
}

func runMigrationUp(t *testing.T, db *sql.DB, version int) error {
	t.Helper()
	var target *Migration
	for i := range migrations {
		if migrations[i].Version == version {
			target = &migrations[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("找不到迁移 %d", version)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if err := target.Up(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func createLegacyTowerFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`CREATE TABLE fact_claims (claim_id TEXT PRIMARY KEY, scope_type TEXT NOT NULL, scope_id TEXT NOT NULL,
			fact_key TEXT NOT NULL, value_text TEXT NOT NULL, value_normalized TEXT NOT NULL,
			cardinality TEXT NOT NULL DEFAULT 'set', stability TEXT NOT NULL DEFAULT 'stable',
			profile_section TEXT NOT NULL DEFAULT 'stable_facts', authority TEXT NOT NULL DEFAULT 'direct_user',
			status TEXT NOT NULL DEFAULT 'active', conflict_group TEXT NOT NULL DEFAULT '',
			confidence REAL NOT NULL DEFAULT 0.5, valid_from TEXT, valid_to TEXT,
			first_observed_at TEXT NOT NULL, last_confirmed_at TEXT NOT NULL,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE fact_evidence (claim_id TEXT NOT NULL, evidence_type TEXT NOT NULL, evidence_id TEXT NOT NULL,
			stance TEXT NOT NULL DEFAULT 'support', weight REAL NOT NULL DEFAULT 1.0,
			observed_at TEXT NOT NULL, metadata TEXT NOT NULL DEFAULT '{}',
			PRIMARY KEY(claim_id, evidence_type, evidence_id, stance))`,
		`CREATE TABLE fact_transitions (transition_id INTEGER PRIMARY KEY AUTOINCREMENT, old_claim_id TEXT,
			new_claim_id TEXT, transition_type TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
			evidence_type TEXT NOT NULL DEFAULT '', evidence_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL)`,
		`CREATE TABLE tower_episodes (id TEXT PRIMARY KEY, group_id TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL, topic TEXT NOT NULL DEFAULT '', event_ts TEXT NOT NULL,
			strength REAL NOT NULL DEFAULT 1.0, last_seen TEXT NOT NULL, users TEXT NOT NULL DEFAULT '[]',
			ref TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, embedding TEXT NOT NULL DEFAULT '',
			importance REAL NOT NULL DEFAULT 0.5, source_ref TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE profile_snapshots (person_id TEXT PRIMARY KEY, profile_version INTEGER NOT NULL DEFAULT 1,
			profile_text TEXT NOT NULL DEFAULT '', fact_claim_ids TEXT NOT NULL DEFAULT '[]',
			evidence_fingerprint TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL,
			manual_edited INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE tower_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE distill_cursor (cursor_key TEXT PRIMARY KEY, last_msg_id INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL)`,
		// c1/c2 同人同键：c2 更新；c4 已 superseded；c3 带一条指向不存在消息的证据。
		`INSERT INTO fact_claims VALUES
			('c1','person','p1','姓名','张三','张三','single','stable','stable_facts','direct_user','active','',0.9,
			 '2026-01-01 00:00:00',NULL,'2026-01-01 00:00:00','2026-01-01 00:00:00',
			 '2026-01-01 00:00:00','2026-01-01 00:00:00')`,
		`INSERT INTO fact_claims VALUES
			('c2','person','p1','姓名','李四','李四','single','stable','stable_facts','direct_user','active','',0.9,
			 '2026-02-01 00:00:00',NULL,'2026-02-01 00:00:00','2026-02-01 00:00:00',
			 '2026-02-01 00:00:00','2026-02-01 00:00:00')`,
		`INSERT INTO fact_claims VALUES
			('c3','person','p1','喜欢_食物','火锅','火锅','set','stable','stable_facts','direct_user','active','',0.8,
			 '2026-02-05 00:00:00',NULL,'2026-02-05 00:00:00','2026-02-05 00:00:00',
			 '2026-02-05 00:00:00','2026-02-05 00:00:00')`,
		`INSERT INTO fact_claims VALUES
			('c4','person','p2','职业','工程师','工程师','single','stable','stable_facts','direct_user','superseded','',0.7,
			 '2026-01-10 00:00:00','2026-03-01 00:00:00','2026-01-10 00:00:00','2026-01-10 00:00:00',
			 '2026-01-10 00:00:00','2026-03-01 00:00:00')`,
		`INSERT INTO fact_evidence VALUES ('c3','message','999999','support',1.0,'2026-02-05 00:00:00','{}')`,
		`INSERT INTO tower_episodes VALUES
			('e1','12345','讨论了周末爬山','爬山','2026-02-10 10:00:00',1.2,'2026-02-10 10:00:00',
			 '["p1","p2"]','','2026-02-10 10:00:00','',0.6,'')`,
		`INSERT INTO tower_episodes VALUES
			('e2','','今天整理桌面','整理','2026-02-11 09:00:00',1.0,'2026-02-11 09:00:00',
			 '[]','psyche:act:1','2026-02-11 09:00:00','',0.5,'')`,
		`INSERT INTO profile_snapshots VALUES
			('p1',2,'','["c1","c2","c3"]','','2026-02-15 00:00:00',0)`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("准备旧塔夹具失败: %v (sql=%s)", err, q)
		}
	}
}
