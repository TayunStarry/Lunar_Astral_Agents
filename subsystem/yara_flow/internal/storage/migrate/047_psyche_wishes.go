package migrate

import "database/sql"

// 心灵：愿望池。她自己从念头里长出来的长期目标，用户也可以塞一条。
func init() {
	Register(Migration{
		Version:     47,
		Description: "心灵: 愿望池",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_wishes (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					title TEXT NOT NULL,
					detail TEXT NOT NULL DEFAULT '',
					source TEXT NOT NULL DEFAULT 'self',
					status TEXT NOT NULL DEFAULT 'active',
					progress TEXT NOT NULL DEFAULT '',
					done_condition TEXT NOT NULL DEFAULT '',
					linked_activity TEXT NOT NULL DEFAULT '',
					created_at INTEGER NOT NULL,
					updated_at INTEGER NOT NULL
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_wishes_status
				ON psyche_wishes(status, updated_at DESC)
			`)
			return err
		},
	})
}
