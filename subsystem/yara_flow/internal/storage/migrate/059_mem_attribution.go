package migrate

// 059 补齐最小归属与产出流水：
//   - mem_facts.subject_role（human/bot/system，召回时可按角色过滤）
//   - mem_members（scope 内成员角色，支持本机人工覆盖）
//   - mem_yield（每批产出流水，0 产出也必须留 reason_code=no_output）
//   - mem_rejects.gate（G0/G1/G2，标明在哪道闸被拒）
//
// 与 058 一样是幂等建表 + ALTER，老库重复执行只补缺列。
func init() {
	Register(Migration{
		Version:     59,
		Description: "记忆最小归属与产出流水：mem_members / mem_yield / subject_role / gate",
		Up:          applyMemSchema,
	})
}
