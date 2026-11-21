package migrate

import "database/sql"

// 心灵：待看来源。source=user 的条目由用户明确要求记录，不参与队列淘汰。
func init() {
	Register(Migration{
		Version:     46,
		Description: "心灵: 待看来源",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE psyche_stimuli ADD COLUMN source TEXT NOT NULL DEFAULT 'group'`)
			return err
		},
	})
}
