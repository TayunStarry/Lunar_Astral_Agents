package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     18,
		Description: "扩展 vision_cache 表：增加 file_path 和 accessed_at 字段，支持图片文件磁盘存储",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				ALTER TABLE vision_cache ADD COLUMN file_path TEXT DEFAULT ''
			`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`
				ALTER TABLE vision_cache ADD COLUMN accessed_at DATETIME DEFAULT ''
			`)
			return err
		},
	})
}
