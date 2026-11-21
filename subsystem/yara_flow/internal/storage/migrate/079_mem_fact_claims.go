package migrate

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

// 079 把「事实」从“靠键名名单决定单值/多值”改成 claim 状态机：
// 每条事实自己带 cardinality（single/set）、conflict_group、status，
// 单值冲突不再静默覆盖，也不会两条都算当前。
func init() {
	Register(Migration{
		Version:     79,
		Description: "记忆: 事实 claim 状态机（基数/冲突组/状态/取代）",
		Up:          applyMemFactClaimSchema,
	})
}

func applyMemFactClaimSchema(tx *sql.Tx) error {
	if !tableExists(tx, "mem_facts") {
		return nil
	}
	for _, c := range []struct{ name, def string }{
		{"cardinality", "TEXT NOT NULL DEFAULT 'set'"},
		{"conflict_group", "TEXT NOT NULL DEFAULT ''"},
		{"status", "TEXT NOT NULL DEFAULT 'active'"},
		{"superseded_by", "INTEGER"},
		{"authority", "TEXT NOT NULL DEFAULT 'direct_user'"},
		{"object_person_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := alterColumn(tx, "mem_facts", c.name, c.def); err != nil {
			return err
		}
	}

	// 旧索引只约束 valid_to IS NULL 的行，会把多值事实误拦；状态机接管后必须移除。
	if err := dropLegacyFactIndexes(tx); err != nil {
		return err
	}

	hasColumn := func(column string) bool {
		ok, err := columnExists(tx, "mem_facts", column)
		return err == nil && ok
	}

	// 旧数据先按生命周期回填状态；close_reason 已经写明是取代/裁剪的算 superseded。
	if hasColumn("close_reason") && hasColumn("last_seen_ts") {
		if _, err := tx.Exec(`UPDATE mem_facts SET status = CASE
			WHEN valid_to IS NULL THEN 'active'
			WHEN close_reason IN ('superseded','consolidated_cap','duplicate') THEN 'superseded'
			ELSE 'expired' END`); err != nil {
			return err
		}
		// 同一人同群同键同值只保留最新一条 active，避免建唯一索引时冲突。
		if _, err := tx.Exec(`UPDATE mem_facts SET status='superseded',
			valid_to=COALESCE(valid_to,last_seen_ts),
			invalidated_at=COALESCE(invalidated_at,last_seen_ts),
			close_reason=CASE WHEN close_reason='' THEN 'duplicate' ELSE close_reason END
			WHERE status='active' AND id NOT IN (
				SELECT MAX(id) FROM mem_facts WHERE status='active'
				GROUP BY person_id, scope_id, fact_key, value_text
			)`); err != nil {
			return err
		}
	}

	// conflict_group 回填：存量不知道单值/多值，统一按多值（值不同不冲突），
	// 避免迁移阶段误把本该并存的事实关掉。
	if hasColumn("scope_id") && hasColumn("fact_key") {
		type groupUpdate struct {
			id    int64
			group string
		}
		rows, err := tx.Query(`SELECT id, scope_id, fact_key, value_text FROM mem_facts`)
		if err != nil {
			return err
		}
		var updates []groupUpdate
		for rows.Next() {
			var (
				id                int64
				scopeID, key, val string
			)
			if err := rows.Scan(&id, &scopeID, &key, &val); err != nil {
				rows.Close()
				return err
			}
			updates = append(updates, groupUpdate{id: id, group: legacyFactConflictGroup(scopeID, key, val)})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, u := range updates {
			if _, err := tx.Exec(`UPDATE mem_facts SET conflict_group=? WHERE id=?`, u.group, u.id); err != nil {
				return err
			}
		}
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS mem_fact_transitions (
		  id INTEGER PRIMARY KEY AUTOINCREMENT,
		  old_fact_id INTEGER,
		  new_fact_id INTEGER,
		  transition_type TEXT NOT NULL,
		  reason TEXT NOT NULL DEFAULT '',
		  created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS ix_mem_fact_transitions_old ON mem_fact_transitions(old_fact_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS ix_mem_fact_transitions_new ON mem_fact_transitions(new_fact_id, created_at DESC)`,
	}
	if hasColumn("status") && hasColumn("person_id") && hasColumn("scope_id") &&
		hasColumn("fact_key") && hasColumn("value_text") && hasColumn("conflict_group") &&
		hasColumn("last_seen_ts") {
		stmts = append(stmts,
			`CREATE UNIQUE INDEX IF NOT EXISTS ux_mem_facts_current
			  ON mem_facts(person_id, scope_id, fact_key, value_text)
			  WHERE status IN ('active','conflicted')`,
			`CREATE INDEX IF NOT EXISTS ix_mem_facts_conflict
			  ON mem_facts(person_id, scope_id, conflict_group, status)`,
			`CREATE INDEX IF NOT EXISTS ix_mem_facts_status
			  ON mem_facts(status, last_seen_ts DESC)`)
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("事实 claim 迁移失败: %w", err)
		}
	}
	return nil
}

// legacyFactConflictGroup 迁移期只按多值口径算组，避免误关旧数据。
func legacyFactConflictGroup(scopeID, key, value string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
	sum := sha256.Sum256([]byte(strings.Join([]string{scopeID, key, normalized}, "\x00")))
	return hex.EncodeToString(sum[:16])
}
