package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     16,
		Description: "记忆系统: 新增 event_time 列，记录对话实际发生时间",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE memory_fragments ADD COLUMN event_time DATETIME`)
			if err != nil {
				// 列已存在时忽略错误（SQLite 不支持 IF NOT EXISTS for ALTER TABLE）
				return nil
			}
			return nil
		},
	})
}
