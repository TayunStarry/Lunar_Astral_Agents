package migrate

import (
	"database/sql"
)

// 心灵：办公任务表。任务身份、步骤台账、产物、预算与状态都挂在这一行上，
// 不再依赖一次函数调用的生命周期。
func init() {
	Register(Migration{
		Version:     52,
		Description: "心灵: 办公任务表",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_tasks (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					origin TEXT NOT NULL DEFAULT 'psyche',
					source_group TEXT NOT NULL DEFAULT '',
					source_session TEXT NOT NULL DEFAULT '',
					requester TEXT NOT NULL DEFAULT '',
					goal TEXT NOT NULL DEFAULT '',
					target TEXT NOT NULL DEFAULT '',
					title TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL DEFAULT 'queued',
					step_no INTEGER NOT NULL DEFAULT 0,
					steps TEXT NOT NULL DEFAULT '',
					artifacts TEXT NOT NULL DEFAULT '',
					acceptance TEXT NOT NULL DEFAULT '',
					tokens_used INTEGER NOT NULL DEFAULT 0,
					budget_tokens INTEGER NOT NULL DEFAULT 0,
					attempts INTEGER NOT NULL DEFAULT 0,
					last_error TEXT NOT NULL DEFAULT '',
					result TEXT NOT NULL DEFAULT '',
					created_at INTEGER NOT NULL,
					started_at INTEGER NOT NULL DEFAULT 0,
					updated_at INTEGER NOT NULL,
					finished_at INTEGER NOT NULL DEFAULT 0
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`
				CREATE INDEX IF NOT EXISTS idx_psyche_tasks_status
				ON psyche_tasks(status, created_at)
			`)
			return err
		},
	})
}
