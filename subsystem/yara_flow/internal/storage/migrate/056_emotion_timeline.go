package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     56,
		Description: "心情系统: bot_emotion 增加来由/置信度/平复水位/小波动累计/已注入ID，新增 emotion_timeline 时间线",
		Up: func(tx *sql.Tx) error {
			cols := []struct {
				name string
				ddl  string
			}{
				{"reason", `ALTER TABLE bot_emotion ADD COLUMN reason TEXT NOT NULL DEFAULT ''`},
				{"confidence", `ALTER TABLE bot_emotion ADD COLUMN confidence REAL NOT NULL DEFAULT 0`},
				{"last_noted_mood", `ALTER TABLE bot_emotion ADD COLUMN last_noted_mood REAL NOT NULL DEFAULT 0.7`},
				{"since_inject", `ALTER TABLE bot_emotion ADD COLUMN since_inject REAL NOT NULL DEFAULT 0`},
				{"last_injected_id", `ALTER TABLE bot_emotion ADD COLUMN last_injected_id INTEGER NOT NULL DEFAULT 0`},
			}
			for _, c := range cols {
				exists, err := columnExists(tx, "bot_emotion", c.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(c.ddl); err != nil {
					return err
				}
			}

			if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS emotion_timeline (
				id          INTEGER PRIMARY KEY AUTOINCREMENT,
				group_id    TEXT NOT NULL DEFAULT '',
				group_name  TEXT NOT NULL DEFAULT '',
				person_id   TEXT NOT NULL DEFAULT '',
				person_name TEXT NOT NULL DEFAULT '',
				initiator   TEXT NOT NULL DEFAULT 'user',
				kind        TEXT NOT NULL DEFAULT 'judge',
				mood        REAL NOT NULL DEFAULT 0.7,
				delta       REAL NOT NULL DEFAULT 0,
				reason      TEXT NOT NULL DEFAULT '',
				confidence  REAL NOT NULL DEFAULT 0,
				minor       INTEGER NOT NULL DEFAULT 0,
				created_at  TEXT NOT NULL
			)`); err != nil {
				return err
			}
			_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_emotion_timeline_created ON emotion_timeline(created_at)`)
			return err
		},
	})
}

func columnExists(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notnull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}
