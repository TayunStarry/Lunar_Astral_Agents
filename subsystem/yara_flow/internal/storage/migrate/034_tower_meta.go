package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     34,
		Description: "tower_meta：记忆塔内部键值元数据（记录存量治理时间等一次性/周期性任务进度）",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS tower_meta (
				key        TEXT PRIMARY KEY,
				value      TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`)
			return err
		},
	})
}
