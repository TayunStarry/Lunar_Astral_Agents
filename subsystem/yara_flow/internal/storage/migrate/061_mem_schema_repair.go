package migrate

// 061 重放记忆表幂等 schema：
//   - 兜底 058/059 的 DDL（适用于「版本号已记录但表没跟上」的环境；本机实测 version=57，会自然补跑）；
//   - 建 mem_members / mem_yield；
//   - 补 mem_facts.subject_role / value_note、mem_episodes.subject_role / owner_*、
//     mem_rejects.gate / batch_id、mem_yield.fact_*；
//   - 补 v4.4-lite 的证据锚点列 evidence_quote / quote_start / quote_end；
//   - 补 7 项结构约束（单值键唯一索引、生命周期/JSON 触发器、成员枚举、profile 回指）。
//
// DDL 只在 migrate/mem_schema.go 维护一份，迁移只调用它，避免文档与 DDL 漂移。
// 建表函数本身幂等（CREATE ... IF NOT EXISTS + alterColumn 忽略 duplicate column），
// 重复执行不会报错。
func init() {
	Register(Migration{
		Version:     61,
		Description: "补齐记忆运行所需列/表、证据锚点列与结构约束（兜底 058/059 未落库）",
		Up:          applyMemSchema,
	})
}
