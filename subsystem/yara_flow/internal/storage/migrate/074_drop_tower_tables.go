package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version: 74,
		Description: "删除旧四层记忆塔表（依赖 073：fact_claims / tower_episodes / profile_snapshots 已导入并逐条对账通过；" +
			"对账不通过时 073 会中止，本迁移不会执行）",
		Up: dropTowerTables,
	})
}

// dropTowerTables 删除旧塔的全部表。只在 073 成功后执行：
// 073 内置逐条对账，任何旧行在新表找不到映射都会返回错误并中止迁移链。
func dropTowerTables(tx *sql.Tx) error {
	for _, name := range []string{
		"fact_claims",
		"fact_evidence",
		"fact_transitions",
		"profile_snapshots",
		"tower_episodes",
		"tower_meta",
		"distill_cursor",
	} {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS ` + name); err != nil {
			return err
		}
	}
	return nil
}
