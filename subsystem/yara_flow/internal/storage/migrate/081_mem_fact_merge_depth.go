package migrate

import "database/sql"

// 081 给已经合并过的事实补 merge_depth。
// 081 之前生成的合并结果没有这个标记，后台整理可能把它们再合并一次；
// 这里按 consolidate_base 流水一次性补上，之后这些摘要不再参与合并。
func init() {
	Register(Migration{
		Version:     81,
		Description: "记忆: 已合并事实补 merge_depth，避免反复改写",
		Up:          applyMemFactMergeDepth,
	})
}

func applyMemFactMergeDepth(tx *sql.Tx) error {
	if !tableExists(tx, "mem_facts") || !tableExists(tx, "mem_fact_transitions") {
		return nil
	}
	if ok, err := columnExists(tx, "mem_facts", "value_note"); err != nil || !ok {
		return err
	}
	_, err := tx.Exec(`UPDATE mem_facts SET value_note = CASE
		WHEN json_valid(value_note) THEN json_set(value_note, '$.merge_depth', 1)
		ELSE '{"merge_depth":1}' END
		WHERE id IN (
			SELECT new_fact_id FROM mem_fact_transitions
			WHERE transition_type='consolidate_base' AND new_fact_id IS NOT NULL
		)
		AND (value_note='' OR (json_valid(value_note) AND json_extract(value_note, '$.merge_depth') IS NULL))`)
	return err
}
