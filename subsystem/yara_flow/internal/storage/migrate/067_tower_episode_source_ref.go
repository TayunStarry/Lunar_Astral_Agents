package migrate

import "database/sql"

// 067 给 tower_episodes 加 source_ref：这条经历出自哪次会话调用（task:<id>/ev:<seq>）。
// 和 ref 分开存：ref 是写入侧去重键（psyche:act:<id> / msg:a-b，见 StoreEpisode），
// 把任务地址塞进 ref 会让同一件事被当成新条目重复写入。
func init() {
	Register(Migration{
		Version:     67,
		Description: "情景记忆增加 source_ref（经历可回溯到会话事件）",
		Up: func(tx *sql.Tx) error {
			// 表不存在（极少见：旧库被手工裁过 / 测试只建部分表）就跳过，不把整条迁移链打断。
			var exists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='tower_episodes'`).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return nil
			}
			// 兼容旧库：列已存在则跳过。ADD COLUMN 在 SQLite 无法 IF NOT EXISTS，改查表结构。
			var has int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tower_episodes') WHERE name='source_ref'`).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.Exec(`ALTER TABLE tower_episodes ADD COLUMN source_ref TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
