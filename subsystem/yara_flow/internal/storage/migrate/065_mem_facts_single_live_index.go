package migrate

// 065 删除单值键 live 唯一索引；单值/多值统一交给 claim 的 cardinality 管理。
func init() {
	Register(Migration{
		Version:     65,
		Description: "删除 ux_mem_facts_single_live / ux_mem_facts_live，单值/多值改由 claim 基数决定",
		Up:          dropLegacyFactIndexes,
	})
}
