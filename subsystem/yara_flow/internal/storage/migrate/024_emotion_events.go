package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     24,
		Description: "情绪事件台账: 新增 emotion_events 表（记录谁/哪个群/起因，让语瞳能解释为什么心情差）",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS emotion_events (
				id          INTEGER PRIMARY KEY AUTOINCREMENT,
				kind        TEXT NOT NULL,
				person_name TEXT NOT NULL,
				group_name  TEXT NOT NULL,
				platform    TEXT NOT NULL,
				snippet     TEXT NOT NULL,
				emotion     TEXT NOT NULL,
				created_at  TEXT NOT NULL
			)`)
			return err
		},
	})
}
