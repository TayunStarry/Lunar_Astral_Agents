package migrate

import (
	"database/sql"
	"strings"
)

// 心灵：B 站评论线程快照 + 她发出去的评论/回复（用于测试期清理）。
func init() {
	Register(Migration{
		Version:     51,
		Description: "心灵: B站评论线程与 outbox",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`ALTER TABLE psyche_bili_events ADD COLUMN thread_text TEXT NOT NULL DEFAULT ''`); err != nil {
				// 新库在 050 刚建表时也可能已经有列；重复添加直接跳过。
				if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
					return err
				}
			}
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_bili_outbox (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					event_id INTEGER NOT NULL DEFAULT 0,
					kind TEXT NOT NULL DEFAULT 'comment',
					aid INTEGER NOT NULL DEFAULT 0,
					bvid TEXT NOT NULL DEFAULT '',
					video_title TEXT NOT NULL DEFAULT '',
					root_rpid INTEGER NOT NULL DEFAULT 0,
					parent_rpid INTEGER NOT NULL DEFAULT 0,
					rpid INTEGER NOT NULL DEFAULT 0,
					content TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL DEFAULT 'pending',
					test INTEGER NOT NULL DEFAULT 0,
					error TEXT NOT NULL DEFAULT '',
					created_at INTEGER NOT NULL,
					updated_at INTEGER NOT NULL
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_bili_outbox_status
				ON psyche_bili_outbox(status, created_at DESC)
			`)
			return err
		},
	})
}
