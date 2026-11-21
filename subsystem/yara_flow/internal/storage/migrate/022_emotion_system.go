package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     22,
		Description: "情绪系统: 新增 bot_emotion 表，清理废弃的 self_profile 表",
		Up: func(tx *sql.Tx) error {
			// 旧的自我认知系统已删除，其独立表一并清掉
			if _, err := tx.Exec(`DROP TABLE IF EXISTS self_profile`); err != nil {
				return err
			}
			// 语瞳全局情绪快照（单行），供跨会话延续
			_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS bot_emotion (
				id          INTEGER PRIMARY KEY CHECK (id = 1),
				happiness   REAL NOT NULL DEFAULT 0.6,
				energy      REAL NOT NULL DEFAULT 0.7,
				calmness    REAL NOT NULL DEFAULT 0.7,
				excitement  REAL NOT NULL DEFAULT 0.5,
				curiosity   REAL NOT NULL DEFAULT 0.5,
				boredom     REAL NOT NULL DEFAULT 0.2,
				updated_at  TEXT NOT NULL
			)`)
			return err
		},
	})
}
