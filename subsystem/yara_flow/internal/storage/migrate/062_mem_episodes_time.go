package migrate

// 062 给 mem_episodes 补时间窗与规模列（start_ts / end_ts / msg_count / char_len / kind / title_src）。
// DDL 仍只在 migrate/mem_schema.go 维护一份，这里调用幂等的增量函数，避免两处定义漂移。
func init() {
	Register(Migration{
		Version:     62,
		Description: "mem_episodes 增加时间窗与规模列（start_ts/end_ts/msg_count/char_len/kind/title_src）",
		Up:          applyMemEpisodeTimeSchema,
	})
}
