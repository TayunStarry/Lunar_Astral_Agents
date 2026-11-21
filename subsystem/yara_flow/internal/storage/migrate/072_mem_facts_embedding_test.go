package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// TestMigration072MemFactsEmbedding 从 v71 跑到 072，验证：
//   - 四个向量列补齐，存量行保持 NULL；
//   - live 作用域索引建好；
//   - 重复执行幂等（SQLite 的 ADD COLUMN 不支持 IF NOT EXISTS，靠 pragma 探测）。
func TestMigration072MemFactsEmbedding(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "mig072.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	for _, q := range []string{
		`CREATE TABLE version (version INTEGER NOT NULL)`,
		`INSERT INTO version VALUES (71)`,
		// 复刻 v71 的 mem_facts：只有事实本体列，没有向量列。
		`CREATE TABLE mem_facts (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			person_id  TEXT NOT NULL,
			scope_id   TEXT NOT NULL DEFAULT '',
			fact_key   TEXT NOT NULL,
			value_text TEXT NOT NULL,
			valid_from INTEGER NOT NULL,
			valid_to   INTEGER
		)`,
		`INSERT INTO mem_facts(person_id, scope_id, fact_key, value_text, valid_from)
			VALUES ('p1', 'group:100', '喜欢_食物', '火锅', 1000)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("准备 v71 现场失败: %v (sql=%s)", err, q)
		}
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("迁移 072 失败: %v", err)
	}

	var ver int
	if err := db.QueryRow(`SELECT MAX(version) FROM version`).Scan(&ver); err != nil {
		t.Fatalf("读取版本失败: %v", err)
	}
	if ver != 81 {
		t.Fatalf("迁移后版本=%d，期望 81", ver)
	}

	for _, col := range []string{"embedding", "embedding_model", "embedding_dim", "embedding_at"} {
		if !hasColumn(t, db, "mem_facts", col) {
			t.Errorf("mem_facts 缺列 %s", col)
		}
	}

	var (
		model        string
		dim, at      int
		embeddingRaw sql.NullString
	)
	if err := db.QueryRow(`SELECT embedding_model, embedding_dim, embedding_at, embedding
		FROM mem_facts WHERE id = 1`).Scan(&model, &dim, &at, &embeddingRaw); err != nil {
		t.Fatalf("读取存量行失败: %v", err)
	}
	if model != "" || dim != 0 || at != 0 {
		t.Errorf("存量行向量元数据应为零值，实际 model=%q dim=%d at=%d", model, dim, at)
	}
	if embeddingRaw.Valid {
		t.Errorf("存量行 embedding 应为 NULL，实际 %q", embeddingRaw.String)
	}

	var idx int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='index' AND name='ix_mem_facts_scope_live'`).Scan(&idx); err != nil {
		t.Fatalf("查询索引失败: %v", err)
	}
	if idx == 0 {
		t.Error("缺 live 作用域索引 ix_mem_facts_scope_live")
	}

	// 重复执行不得因列已存在而失败。
	if err := Migrate(db); err != nil {
		t.Fatalf("迁移重复执行失败: %v", err)
	}
}
