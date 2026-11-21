package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     28,
		Description: "蒸馏游标：记录每个群/全局已提炼到哪条原文消息，避免重复提炼",
		Up: func(tx *sql.Tx) error {
			stmts := []string{
				`CREATE TABLE IF NOT EXISTS distill_cursor (
					cursor_key  TEXT PRIMARY KEY,   -- "group:{group_id}" 或 "global"
					last_msg_id INTEGER NOT NULL DEFAULT 0,  -- 已提炼到 messages.id
					updated_at  TEXT NOT NULL
				)`,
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
