package migrate

import "database/sql"

// 心灵：B 站互动事件（别人 @ 她 / 回复她）。
// 只记感知到的事，是否回复由她下一次思考决定。
func init() {
	Register(Migration{
		Version:     50,
		Description: "心灵: B站互动事件",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_bili_events (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					kind TEXT NOT NULL DEFAULT 'at',
					source_id INTEGER NOT NULL DEFAULT 0,
					rpid INTEGER NOT NULL DEFAULT 0,
					root_rpid INTEGER NOT NULL DEFAULT 0,
					aid INTEGER NOT NULL DEFAULT 0,
					bvid TEXT NOT NULL DEFAULT '',
					video_title TEXT NOT NULL DEFAULT '',
					actor_mid INTEGER NOT NULL DEFAULT 0,
					actor_name TEXT NOT NULL DEFAULT '',
					content TEXT NOT NULL DEFAULT '',
					my_comment TEXT NOT NULL DEFAULT '',
					event_time INTEGER NOT NULL DEFAULT 0,
					status TEXT NOT NULL DEFAULT 'new',
					created_at INTEGER NOT NULL,
					updated_at INTEGER NOT NULL,
					UNIQUE(kind, source_id)
				)
			`); err != nil {
				return err
			}
			if _, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_bili_events_status
				ON psyche_bili_events(status, event_time DESC)
			`); err != nil {
				return err
			}
			return nil
		},
	})
}
