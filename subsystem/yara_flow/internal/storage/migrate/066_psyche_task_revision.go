package migrate

import "database/sql"

// 066 给 psyche_tasks 加 revision，用于单写者条件更新：
// 更新任务行时带 revision 比较，冲突直接失败，不覆盖别人已经写过的行。
func init() {
	Register(Migration{
		Version:     66,
		Description: "心灵: 办公任务表增加 revision 乐观锁",
		Up: func(tx *sql.Tx) error {
			// 表不存在（极少见：旧库被手工裁过 / 测试只建部分表）就跳过，不把整条迁移链打断。
			var exists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='psyche_tasks'`).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return nil
			}
			// 兼容旧库与重入：列已存在则跳过。ADD COLUMN 在 SQLite 无法 IF NOT EXISTS，改查表结构。
			var has int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('psyche_tasks') WHERE name='revision'`).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.Exec(`ALTER TABLE psyche_tasks ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
