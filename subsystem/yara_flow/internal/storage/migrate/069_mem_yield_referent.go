package migrate

import "database/sql"

// 069 给 mem_yield 补齐指称统计列 referent_ambiguous / referent_external。
// 背景：只有迁移 58/59/61 重放过完整建表语句，61 记为已执行后再新增的列不会补到旧库，
// 导致产出流水写入报「no column named referent_ambiguous」。
// 幂等：列已存在时 alterColumn 会跳过。
func init() {
	Register(Migration{
		Version:     69,
		Description: "mem_yield 补 referent_ambiguous / referent_external 列",
		Up: func(tx *sql.Tx) error {
			return applyMemYieldReferentColumns(tx)
		},
	})
}
