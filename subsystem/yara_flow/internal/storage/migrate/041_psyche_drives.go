package migrate

import "database/sql"

// 心灵 1B：本地心跳与驱力。
func init() {
	Register(Migration{
		Version:     41,
		Description: "心灵: 心跳与驱力字段",
		Up: func(tx *sql.Tx) error {
			cols := []string{
				`ALTER TABLE psyche_state ADD COLUMN d_energy REAL NOT NULL DEFAULT 0.7`,
				`ALTER TABLE psyche_state ADD COLUMN d_boredom REAL NOT NULL DEFAULT 0.2`,
				`ALTER TABLE psyche_state ADD COLUMN d_curiosity REAL NOT NULL DEFAULT 0.5`,
				`ALTER TABLE psyche_state ADD COLUMN d_social REAL NOT NULL DEFAULT 0.3`,
				`ALTER TABLE psyche_state ADD COLUMN d_expression REAL NOT NULL DEFAULT 0.3`,
				`ALTER TABLE psyche_state ADD COLUMN last_tick INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE psyche_state ADD COLUMN sleeping INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE psyche_state ADD COLUMN auto_watch INTEGER NOT NULL DEFAULT 1`,
				`ALTER TABLE psyche_state ADD COLUMN next_autowatch_at INTEGER NOT NULL DEFAULT 0`,
			}
			for _, q := range cols {
				if _, err := tx.Exec(q); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
