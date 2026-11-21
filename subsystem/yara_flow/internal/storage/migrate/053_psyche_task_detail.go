package migrate

import "database/sql"

// 心灵：办公任务详情。任务详情页要能直接看到结果要点与感受，
// 不能只留一段从步骤拼出来的流水账。
func init() {
	Register(Migration{
		Version:     53,
		Description: "心灵: 办公任务详情字段",
		Up: func(tx *sql.Tx) error {
			cols := []string{
				`ALTER TABLE psyche_tasks ADD COLUMN key_points TEXT NOT NULL DEFAULT '[]'`,
				`ALTER TABLE psyche_tasks ADD COLUMN feeling TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE psyche_tasks ADD COLUMN draft TEXT NOT NULL DEFAULT ''`,
			}
			for _, q := range cols {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
