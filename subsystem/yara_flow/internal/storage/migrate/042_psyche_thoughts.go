package migrate

import "database/sql"

// 心灵 1C：轻量念头流（先模板生成，零 LLM，供前端"她在想什么"）。
func init() {
	Register(Migration{
		Version:     42,
		Description: "心灵: 念头流",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_thoughts (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					ts INTEGER NOT NULL,
					kind TEXT NOT NULL DEFAULT 'thought',
					content TEXT NOT NULL,
					importance REAL NOT NULL DEFAULT 0.5,
					source TEXT NOT NULL DEFAULT 'template'
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_thoughts_ts
				ON psyche_thoughts(ts DESC)
			`)
			return err
		},
	})
}
