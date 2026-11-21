package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// TestMigration062And063 从版本 61 的老表结构升级：
// 062 补 mem_episodes 时间窗列，063 补 mem_facts 失效审计列；两者都必须幂等。
func TestMigration062And063(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "migrate-062-063.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`CREATE TABLE version (version INTEGER NOT NULL)`); err != nil {
		t.Fatalf("建 version 表失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO version VALUES (61)`); err != nil {
		t.Fatalf("写版本 61 失败: %v", err)
	}
	// 真实 v61 库里 psyche_tasks 已由 052 建好；夹具不能只建 version 表。
	createPsycheTasksAtV60(t, db)
	// 071 会给 messages 重建 FTS；真实 v61 库的 messages 由 001 建好，夹具需补上。
	createMessagesForFTS(t, db)
	// 老表结构：只有 061 之前的列，缺少 062/063 的新列。
	if _, err := db.Exec(`CREATE TABLE mem_episodes (
		id INTEGER PRIMARY KEY, scope_id TEXT NOT NULL DEFAULT '', event_ts INTEGER NOT NULL DEFAULT 0)`); err != nil {
		t.Fatalf("建老 mem_episodes 失败: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE mem_facts (
		id INTEGER PRIMARY KEY, person_id TEXT NOT NULL DEFAULT '', scope_id TEXT NOT NULL DEFAULT '',
		fact_key TEXT NOT NULL DEFAULT '', value_text TEXT NOT NULL DEFAULT '',
		valid_from INTEGER NOT NULL DEFAULT 0, valid_to INTEGER)`); err != nil {
		t.Fatalf("建老 mem_facts 失败: %v", err)
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("执行 062/063 迁移失败: %v", err)
	}
	var ver int
	if err := db.QueryRow(`SELECT MAX(version) FROM version`).Scan(&ver); err != nil {
		t.Fatalf("读取版本失败: %v", err)
	}
	if ver != 81 {
		t.Fatalf("迁移后版本=%d，期望 81（...078 任务缓存用量，079 事实 claim 状态机，080 补建 mem_state，081 合并深度）", ver)
	}

	for _, col := range []string{"start_ts", "end_ts", "msg_count", "char_len", "kind", "title_src"} {
		if !hasColumn(t, db, "mem_episodes", col) {
			t.Fatalf("062 后 mem_episodes 缺列 %s", col)
		}
	}
	for _, col := range []string{"invalidated_at", "close_reason"} {
		if !hasColumn(t, db, "mem_facts", col) {
			t.Fatalf("063 后 mem_facts 缺列 %s", col)
		}
	}
	for _, idx := range []string{"ix_mem_episodes_time", "ix_mem_facts_history"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&n); err != nil || n == 0 {
			t.Fatalf("缺索引 %s", idx)
		}
	}
	// 064 的积压表。
	if !hasTable(t, db, "mem_ingest_pending") {
		t.Fatalf("064 后缺表 mem_ingest_pending")
	}
	// 079：事实表补 claim 状态机字段。
	for _, col := range []string{"cardinality", "conflict_group", "status", "superseded_by"} {
		if !hasColumn(t, db, "mem_facts", col) {
			t.Fatalf("mem_facts 缺 claim 字段 %s", col)
		}
	}
	for _, col := range []string{"attempts", "abandoned_at", "abandon_reason"} {
		if !hasColumn(t, db, "mem_ingest_pending", col) {
			t.Fatalf("mem_ingest_pending 缺毒丸列 %s", col)
		}
	}

	// 再跑一次必须幂等（不报 duplicate column / index 已存在）。
	if err := Migrate(db); err != nil {
		t.Fatalf("重复迁移应幂等，实得错误: %v", err)
	}
}
