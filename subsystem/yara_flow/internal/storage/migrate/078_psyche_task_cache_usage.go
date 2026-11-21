package migrate

import "database/sql"

// 办公任务记录 prompt 总量与缓存命中量：前端才能显示缓存命中率，
// 不用再去翻 tmp/harness/session-*.jsonl。tokens_used 仍是折算后的花费。
func init() {
	Register(Migration{
		Version:     78,
		Description: "心灵: 办公任务记录 prompt 与缓存命中 token",
		Up: func(tx *sql.Tx) error {
			// 有些迁移测试只建了自己关心的小表；没有 psyche_tasks 就跳过。
			if !tableExists(tx, "psyche_tasks") {
				return nil
			}
			for _, q := range []string{
				`ALTER TABLE psyche_tasks ADD COLUMN prompt_tokens INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE psyche_tasks ADD COLUMN cache_hit_tokens INTEGER NOT NULL DEFAULT 0`,
			} {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
