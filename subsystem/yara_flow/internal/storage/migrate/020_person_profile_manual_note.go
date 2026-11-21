package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     20,
		Description: "人物画像: 新增 manual_note 人工备注字段",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE person_profiles ADD COLUMN manual_note TEXT DEFAULT ''`)
			return err
		},
	})
}
