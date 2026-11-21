package migrate

// 063 给 mem_facts 补失效审计列（invalidated_at / close_reason），并为历史查询建索引。
// 不回填：存量 closed 行的 invalidated_at 保持 NULL，读侧只能表述为「系统记录于 valid_to」，
// 不能把批处理日期写成真实改口时间。
func init() {
	Register(Migration{
		Version:     63,
		Description: "mem_facts 增加失效审计列 invalidated_at / close_reason，支持历史召回",
		Up:          applyMemFactHistorySchema,
	})
}
