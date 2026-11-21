package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     26,
		Description: "清理旧记忆系统表（重生单轨，清空旧数据）",
		Up: func(tx *sql.Tx) error {
			// 旧记忆系统已整体切换为四层记忆塔(internal/tower)，其数据作废，
			// 人物画像/图谱/长期记忆全部改由塔重新累计。幂等 DROP 旧表。
			stmts := []string{
				`DROP TABLE IF EXISTS memory_fragments`,
				`DROP TABLE IF EXISTS graph_entities`,
				`DROP TABLE IF EXISTS graph_relations`,
				`DROP TABLE IF EXISTS person_profiles`,
			}
			for _, stmt := range stmts {
				if _, err := tx.Exec(stmt); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
