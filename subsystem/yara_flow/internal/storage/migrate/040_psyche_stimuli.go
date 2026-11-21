package migrate

import "database/sql"

// 心灵 1A.2：群聊里出现的 B 站链接只入待看队列，不自动观看。
func init() {
	Register(Migration{
		Version:     40,
		Description: "心灵: 群聊 B 站链接待看队列",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_stimuli (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					kind TEXT NOT NULL DEFAULT 'bilibili_link',
					ref_id TEXT NOT NULL,
					url TEXT NOT NULL DEFAULT '',
					context TEXT NOT NULL DEFAULT '',
					group_id TEXT NOT NULL DEFAULT '',
					person_id TEXT NOT NULL DEFAULT '',
					sender_name TEXT NOT NULL DEFAULT '',
					interest REAL NOT NULL DEFAULT 0.5,
					status TEXT NOT NULL DEFAULT 'pending',
					created_at INTEGER NOT NULL,
					opened_at INTEGER NOT NULL DEFAULT 0
				)
			`); err != nil {
				return err
			}
			if _, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_stimuli_status
				ON psyche_stimuli(status, created_at DESC)
			`); err != nil {
				return err
			}
			if _, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_stimuli_ref
				ON psyche_stimuli(ref_id, created_at)
			`); err != nil {
				return err
			}
			if _, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_stimuli_group
				ON psyche_stimuli(group_id, created_at)
			`); err != nil {
				return err
			}
			return nil
		},
	})
}
