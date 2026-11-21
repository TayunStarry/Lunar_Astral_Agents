package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     31,
		Description: "tower_episodes 增加 importance 列（情景事件的重要度/星级，召回权重用，默认 1.0）",
		Up: func(tx *sql.Tx) error {
			// 兼容旧库：列已存在则跳过。ADD COLUMN 在 SQLite 无法 IF NOT EXISTS，改查表结构。
			var has int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tower_episodes') WHERE name='importance'`).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.Exec(`ALTER TABLE tower_episodes ADD COLUMN importance REAL NOT NULL DEFAULT 1.0`); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
