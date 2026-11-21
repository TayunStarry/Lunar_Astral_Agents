package migrate

import "database/sql"

// mem_facts 的向量列。mem_episodes.embedding 在 058 建表时已有，这里只补事实侧。
//
// 存量行 embedding 保持 NULL：语义召回跳过空向量，后续由 cmd/memory-backfill 补齐。
// SQLite 的 ADD COLUMN 没有 IF NOT EXISTS，先查 pragma_table_info 再改，保证可重复执行。
func init() {
	Register(Migration{
		Version:     72,
		Description: "mem_facts 增加 embedding/embedding_model/embedding_dim/embedding_at 与 live 作用域索引",
		Up: func(tx *sql.Tx) error {
			columns := []struct {
				name string
				ddl  string
			}{
				{"embedding", `ALTER TABLE mem_facts ADD COLUMN embedding BLOB`},
				{"embedding_model", `ALTER TABLE mem_facts ADD COLUMN embedding_model TEXT NOT NULL DEFAULT ''`},
				{"embedding_dim", `ALTER TABLE mem_facts ADD COLUMN embedding_dim INTEGER NOT NULL DEFAULT 0`},
				{"embedding_at", `ALTER TABLE mem_facts ADD COLUMN embedding_at INTEGER NOT NULL DEFAULT 0`},
			}
			for _, c := range columns {
				var n int
				if err := tx.QueryRow(
					`SELECT COUNT(*) FROM pragma_table_info('mem_facts') WHERE name = ?`, c.name).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					continue
				}
				if _, err := tx.Exec(c.ddl); err != nil {
					return err
				}
			}
			_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS ix_mem_facts_scope_live
				ON mem_facts(scope_id, valid_to)`)
			return err
		},
	})
}
