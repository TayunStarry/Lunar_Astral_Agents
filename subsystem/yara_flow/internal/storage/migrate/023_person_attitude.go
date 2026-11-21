package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     23,
		Description: "人物画像: 新增 attitude 字段（语瞳对特定对象的情绪倾向，-1..1）",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE person_profiles ADD COLUMN attitude REAL NOT NULL DEFAULT 0`)
			return err
		},
	})
}
