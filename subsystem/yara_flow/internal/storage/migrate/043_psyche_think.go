package migrate

import "database/sql"

// 心灵 1D：低频 LLM 思考。记录上次思考时间，给心跳判断是否到点。
func init() {
	Register(Migration{
		Version:     43,
		Description: "心灵: 思考时间戳",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE psyche_state ADD COLUMN last_think_at INTEGER NOT NULL DEFAULT 0`)
			return err
		},
	})
}
