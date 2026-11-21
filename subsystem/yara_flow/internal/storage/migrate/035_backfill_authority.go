package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     35,
		Description: "回填 fact_claims.authority：从 fact_transitions 的 assert 记录还原真实出处（此前 learner 等模型来源被一律错标为 direct_user）",
		Up: func(tx *sql.Tx) error {
			// 历史 bug：defaultAuthority 把 learner/profile/governance 等模型来源统统写成 direct_user，
			// 导致前端把"模型蒸馏推断的"显示成"用户明确说出"。
			// 每条 claim 首次落库时会在 fact_transitions 记一条 transition_type='assert'、
			// evidence_type=写入来源 的记录，据此还原出处。
			// 只改当前被错标为 direct_user、且能找到来源记录的行；还原不出的一律保留原值（COALESCE 兜底）。
			_, err := tx.Exec(`
				UPDATE fact_claims SET authority = COALESCE(
					(SELECT CASE t.evidence_type
						WHEN 'person_fact'  THEN 'direct_user'      -- 用户原话的正则抽取
						WHEN 'direct_user'  THEN 'direct_user'
						WHEN 'manual'       THEN 'manual'
						WHEN 'webui'        THEN 'manual'
						WHEN 'imported'     THEN 'imported'
						WHEN 'learner'      THEN 'summary_derived'  -- LLM 蒸馏
						WHEN 'profile'      THEN 'summary_derived'
						WHEN 'governance'   THEN 'summary_derived'  -- 记忆治理
						WHEN 'consolidation' THEN 'summary_derived'
						ELSE NULL
					 END
					 FROM fact_transitions t
					 WHERE t.new_claim_id = fact_claims.claim_id AND t.transition_type = 'assert'
					 ORDER BY t.transition_id ASC LIMIT 1),
					authority)
				WHERE authority = 'direct_user'
				  AND EXISTS (
					SELECT 1 FROM fact_transitions t2
					WHERE t2.new_claim_id = fact_claims.claim_id AND t2.transition_type = 'assert'
				  )`)
			return err
		},
	})
}
