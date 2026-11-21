package migrate

import "database/sql"

// 心灵模块 MVP：只建"看 B 站、写总结、不说话"这条纵向切片需要的两张表。
// 情绪、驱力、念头、日记、愿望等表留给后续迁移，不在这里预建。
func init() {
	Register(Migration{
		Version:     39,
		Description: "心灵 MVP: 状态与活动日志",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_state (
					id INTEGER PRIMARY KEY CHECK (id = 1),
					enabled INTEGER NOT NULL DEFAULT 0,
					activity_kind TEXT NOT NULL DEFAULT '',
					activity_title TEXT NOT NULL DEFAULT '',
					activity_started_at INTEGER NOT NULL DEFAULT 0,
					activity_until INTEGER NOT NULL DEFAULT 0,
					activity_note TEXT NOT NULL DEFAULT '',
					recent_kind TEXT NOT NULL DEFAULT '',
					recent_title TEXT NOT NULL DEFAULT '',
					recent_summary TEXT NOT NULL DEFAULT '',
					recent_note TEXT NOT NULL DEFAULT '',
					recent_at INTEGER NOT NULL DEFAULT 0,
					last_error TEXT NOT NULL DEFAULT '',
					updated_at INTEGER NOT NULL DEFAULT 0
				)
			`); err != nil {
				return err
			}

			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_acts (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					ts INTEGER NOT NULL,
					activity TEXT NOT NULL,
					target TEXT NOT NULL DEFAULT '',
					title TEXT NOT NULL DEFAULT '',
					result TEXT NOT NULL DEFAULT '',
					note TEXT NOT NULL DEFAULT '',
					ok INTEGER NOT NULL DEFAULT 1,
					tokens INTEGER NOT NULL DEFAULT 0,
					duration_ms INTEGER NOT NULL DEFAULT 0,
					error TEXT NOT NULL DEFAULT ''
				)
			`); err != nil {
				return err
			}

			if _, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_acts_ts
				ON psyche_acts(ts DESC)
			`); err != nil {
				return err
			}

			return nil
		},
	})
}
