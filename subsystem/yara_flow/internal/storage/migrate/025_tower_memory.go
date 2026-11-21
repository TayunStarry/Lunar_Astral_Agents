package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     25,
		Description: "清理旧四层记忆塔存储表（换新即清旧：tower 改为确定性账本，旧表作废）",
		Up: func(tx *sql.Tx) error {
			stmts := []string{
				`DROP TABLE IF EXISTS tower_memories`,
				`DROP TABLE IF EXISTS tower_knowledge_graph`,
				`DROP TABLE IF EXISTS tower_version_log`,
			}
			for _, s := range stmts {
				if _, err := tx.Exec(s); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
