package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     17,
		Description: "图片去重: 新增 vision_cache 表，缓存图片分析结果，避免相同图片重复调用 VLM",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS vision_cache (
					hash TEXT PRIMARY KEY,
					description TEXT NOT NULL,
					created_at DATETIME DEFAULT CURRENT_TIMESTAMP
				)
			`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS idx_vision_cache_hash ON vision_cache(hash)`)
			return err
		},
	})
}
