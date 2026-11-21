package migrate

import (
	"database/sql"
	"strings"
)

// 心灵办公：给任务补上"工单"与"验收结论"。
// brief 是心灵写下的完整契约（目标/交付物/输入/参考链接/完成标准），
// 执行器只按它干活；verdict 记录这次到底算做完、做了一半还是没做成。
func init() {
	Register(Migration{
		Version:     54,
		Description: "心灵办公: 任务工单与验收结论",
		Up: func(tx *sql.Tx) error {
			columns := []struct {
				name string
				ddl  string
			}{
				{"brief", `ALTER TABLE psyche_tasks ADD COLUMN brief TEXT NOT NULL DEFAULT ''`},
				{"verdict", `ALTER TABLE psyche_tasks ADD COLUMN verdict TEXT NOT NULL DEFAULT ''`},
				{"failure_code", `ALTER TABLE psyche_tasks ADD COLUMN failure_code TEXT NOT NULL DEFAULT ''`},
				{"wish_id", `ALTER TABLE psyche_tasks ADD COLUMN wish_id INTEGER NOT NULL DEFAULT 0`},
			}
			for _, c := range columns {
				if _, err := tx.Exec(c.ddl); err != nil {
					// 新库可能已经在建表时带上这些列；重复添加直接跳过。
					if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
						return err
					}
				}
			}
			return nil
		},
	})
}
