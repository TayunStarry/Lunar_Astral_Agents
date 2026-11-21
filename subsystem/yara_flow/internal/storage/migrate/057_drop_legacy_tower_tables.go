package migrate

import "database/sql"

// 057 收掉早期四层记忆模型遗留的三张表。
//
// 025 早就声明要删它们，但那是"新库建完就删"的写法；对已经跑过 025 的库，
// 表会一直留着。实测 tower_memories / tower_knowledge_graph 恒为 0 行，
// tower_version_log 只有 1 行旧日志，代码里除 025 外没有任何读写点。
//
// 删表对"新库"是空操作，对"老库"是补上 025 没做完的事，因此可重复执行。
func init() {
	Register(Migration{
		Version:     57,
		Description: "删除四层记忆模型遗留表：tower_memories / tower_knowledge_graph / tower_version_log",
		Up: func(tx *sql.Tx) error {
			for _, sqlText := range []string{
				`DROP TABLE IF EXISTS tower_memories`,
				`DROP TABLE IF EXISTS tower_knowledge_graph`,
				`DROP TABLE IF EXISTS tower_version_log`,
			} {
				if _, err := tx.Exec(sqlText); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
