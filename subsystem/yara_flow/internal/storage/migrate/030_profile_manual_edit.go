package migrate

import (
	"database/sql"
	"strings"
)

func init() {
	Register(Migration{
		Version:     30,
		Description: "画像投影快照增加手动编辑标记（manual_edited），防止投影自动覆盖手工修正内容",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`ALTER TABLE profile_snapshots ADD COLUMN manual_edited INTEGER NOT NULL DEFAULT 0`); err != nil {
				if !isDupColumn(err) {
					return err
				}
			}
			return nil
		},
	})
}

// isDupColumn 判断是否"duplicate column"错误（SQLite 迁移幂等用）。
func isDupColumn(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "duplicate column")
}
