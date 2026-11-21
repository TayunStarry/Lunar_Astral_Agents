package migrate

import "database/sql"

// 瞳影只保留一张自画像：清理历史遗留的多余记录，保留最近添加的一张。
func init() {
	Register(Migration{
		Version:     38,
		Description: "瞳影: 只保留最近一张自画像，清理多余记录",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				DELETE FROM tong_shadow_portraits
				WHERE rowid NOT IN (
					SELECT rowid FROM tong_shadow_portraits
					ORDER BY created_at DESC, rowid DESC
					LIMIT 1
				)
			`)
			return err
		},
	})
}
