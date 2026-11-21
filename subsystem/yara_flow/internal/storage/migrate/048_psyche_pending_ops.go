package migrate

import "database/sql"

// 心灵：待确认操作。删除/覆盖他人文件、对外评论这类不可逆的事先排队，等人点头再执行。
func init() {
	Register(Migration{
		Version:     48,
		Description: "心灵: 待确认操作队列",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_pending_ops (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					ts INTEGER NOT NULL,
					op TEXT NOT NULL,
					detail TEXT NOT NULL DEFAULT '',
					payload TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL DEFAULT 'pending',
					resolved_at INTEGER
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_pending_ops_status
				ON psyche_pending_ops(status, ts DESC)
			`)
			return err
		},
	})
}
