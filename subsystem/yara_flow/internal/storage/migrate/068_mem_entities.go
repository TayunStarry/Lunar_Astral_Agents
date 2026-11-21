package migrate

import "database/sql"

// 068 新建 mem_entities：群外人物实体（只承载称呼与「谁这么叫他」的关系线索）。
// 幂等：表/索引存在就跳过；不写 mem_members，也不改任何事实归属结构。
func init() {
	Register(Migration{
		Version:     68,
		Description: "群外人物实体表 mem_entities（称呼证据可反查）",
		Up: func(tx *sql.Tx) error {
			return applyMemEntitiesSchema(tx)
		},
	})
}
