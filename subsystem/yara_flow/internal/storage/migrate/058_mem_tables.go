package migrate

// 058 建记忆表（mem_facts / mem_episodes / mem_profiles / mem_state）。
func init() {
	Register(Migration{
		Version:     58,
		Description: "创建记忆表：mem_facts / mem_episodes / mem_profiles / mem_state",
		Up:          applyMemSchema,
	})
}
