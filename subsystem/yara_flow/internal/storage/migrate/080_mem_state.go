package migrate

import "database/sql"

// 080 补建 mem_state。
// 058 建表时还没有这张表，老库升级到当前版本后，情景整理水位没有地方落盘，
// 每次都要按“最近一天”重新扫描。这里幂等补齐，不影响已有表。
func init() {
	Register(Migration{
		Version:     80,
		Description: "记忆: 补建 mem_state（情景整理水位）",
		Up:          applyMemStateSchema,
	})
}

func applyMemStateSchema(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS mem_state (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL
)`)
	return err
}
