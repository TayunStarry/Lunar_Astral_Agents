package migrate

import "database/sql"

// 愿望从"一条记录"升级为可推进的目标：
// 轮次、轮次上限、阻塞原因和连续阻塞次数，都由愿望自己保存。
// 调度只看这些状态，不再扫任务表、不再做相似度/冷却判断。
func init() {
	Register(Migration{
		Version:     76,
		Description: "心灵: 愿望增加轮次与阻塞状态",
		Up: func(tx *sql.Tx) error {
			// 这些单测只建了自己关心的小表，没有 psyche_wishes；没有就跳过，
			// 不能因为一个模块的迁移把别的迁移测试卡死。
			if !tableExists(tx, "psyche_wishes") {
				return nil
			}
			columns := []string{
				`ALTER TABLE psyche_wishes ADD COLUMN rounds_started INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE psyche_wishes ADD COLUMN max_rounds INTEGER NOT NULL DEFAULT 24`,
				`ALTER TABLE psyche_wishes ADD COLUMN blocked_reason TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE psyche_wishes ADD COLUMN blocker_rounds INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE psyche_wishes ADD COLUMN last_round_at INTEGER NOT NULL DEFAULT 0`,
			}
			for _, q := range columns {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
