package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     36,
		Description: "消息表记录图片URL: 新增 image_urls 列，上下文压缩后仍能还原被引用图片的序号与描述",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE messages ADD COLUMN image_urls TEXT NOT NULL DEFAULT ''`)
			return err
		},
	})
}
