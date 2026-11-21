package migrate

import "database/sql"

// 心灵 2A：日记。把一天的念头压成一篇第一人称日记，是重启后连续性的主要来源。
func init() {
	Register(Migration{
		Version:     44,
		Description: "心灵: 日记",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_diaries (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					day TEXT NOT NULL,
					content TEXT NOT NULL,
					mood_summary TEXT NOT NULL DEFAULT '',
					thought_count INTEGER NOT NULL DEFAULT 0,
					created_at INTEGER NOT NULL
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE UNIQUE INDEX IF NOT EXISTS idx_psyche_diary_day
				ON psyche_diaries(day)
			`)
			return err
		},
	})
}
