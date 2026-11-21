package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     29,
		Description: "情景记忆（经历）表 tower_episodes：分群对话总结 + 时间衰减 + 向量 + 召回强化",
		Up: func(tx *sql.Tx) error {
			stmts := []string{
				`CREATE TABLE IF NOT EXISTS tower_episodes (
					id        TEXT PRIMARY KEY,
					group_id  TEXT NOT NULL DEFAULT '',
					summary   TEXT NOT NULL,
					topic     TEXT NOT NULL DEFAULT '',
					event_ts  TEXT NOT NULL,
					strength  REAL NOT NULL DEFAULT 1.0,
					last_seen TEXT NOT NULL,
					users     TEXT NOT NULL DEFAULT '[]',
					ref       TEXT NOT NULL DEFAULT '',
					created_at TEXT NOT NULL,
					embedding TEXT NOT NULL DEFAULT ''
				)`,
				`CREATE INDEX IF NOT EXISTS idx_tower_episodes_group ON tower_episodes(group_id, event_ts)`,
				`CREATE INDEX IF NOT EXISTS idx_tower_episodes_time ON tower_episodes(event_ts)`,
			}
			for _, s := range stmts {
				if _, err := tx.Exec(s); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
