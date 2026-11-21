package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     19,
		Description: "图片URL映射持久化: 新增 vision_image_ref 表，记录 图片URL→本地文件，供插件复用主程序缓存图片，程序重启后不丢失",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS vision_image_ref (
					url TEXT PRIMARY KEY,
					hash TEXT NOT NULL DEFAULT '',
					file_path TEXT NOT NULL DEFAULT '',
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
					accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP
				)
			`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS idx_vision_image_ref_hash ON vision_image_ref(hash)`)
			return err
		},
	})
}
