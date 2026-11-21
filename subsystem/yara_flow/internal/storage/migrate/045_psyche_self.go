package migrate

import "database/sql"

// 心灵 2B：自我卡。只存"会变的那部分自己"，核心人设永远来自配置。
func init() {
	Register(Migration{
		Version:     45,
		Description: "心灵: 自我卡",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`
				CREATE TABLE IF NOT EXISTS psyche_self (
					id INTEGER PRIMARY KEY CHECK (id = 1),
					tastes TEXT NOT NULL DEFAULT '[]',
					doing TEXT NOT NULL DEFAULT '[]',
					caring TEXT NOT NULL DEFAULT '[]',
					narrative TEXT NOT NULL DEFAULT '',
					updated_at INTEGER NOT NULL DEFAULT 0
				)
			`); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT OR IGNORE INTO psyche_self (id) VALUES (1)`)
			return err
		},
	})
}
