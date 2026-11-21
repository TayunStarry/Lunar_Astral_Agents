package migrate

import "database/sql"

// 愿望增加"下一轮方向"：模型只指定下一轮想怎么做，
// 进度仍由办公任务的结果自动回写，避免模型自己编进展。
func init() {
	Register(Migration{
		Version:     77,
		Description: "心灵: 愿望增加下一轮方向",
		Up: func(tx *sql.Tx) error {
			// 有些迁移测试只建了自己关心的小表；没有 psyche_wishes 就跳过。
			if !tableExists(tx, "psyche_wishes") {
				return nil
			}
			_, err := tx.Exec(`ALTER TABLE psyche_wishes ADD COLUMN direction TEXT NOT NULL DEFAULT ''`)
			return err
		},
	})
}
