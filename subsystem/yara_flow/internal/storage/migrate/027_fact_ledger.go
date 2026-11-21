package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     27,
		Description: "确定性记忆账本：事实 claim + 证据 + 状态迁移 + 画像投影快照",
		Up: func(tx *sql.Tx) error {
			stmts := []string{
				`CREATE TABLE IF NOT EXISTS fact_claims (
					claim_id        TEXT PRIMARY KEY,
					scope_type      TEXT NOT NULL,
					scope_id        TEXT NOT NULL,
					fact_key        TEXT NOT NULL,
					value_text      TEXT NOT NULL,
					value_normalized TEXT NOT NULL,
					cardinality     TEXT NOT NULL DEFAULT 'set',
					stability       TEXT NOT NULL DEFAULT 'stable',
					profile_section TEXT NOT NULL DEFAULT 'stable_facts',
					authority       TEXT NOT NULL DEFAULT 'direct_user',
					status          TEXT NOT NULL DEFAULT 'active',
					conflict_group  TEXT NOT NULL DEFAULT '',
					confidence      REAL NOT NULL DEFAULT 0.5,
					valid_from      TEXT,
					valid_to        TEXT,
					first_observed_at   TEXT NOT NULL,
					last_confirmed_at   TEXT NOT NULL,
					created_at      TEXT NOT NULL,
					updated_at      TEXT NOT NULL
				)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_claims_scope ON fact_claims(scope_type, scope_id, status, profile_section)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_claims_conflict ON fact_claims(scope_type, scope_id, conflict_group, status)`,
				`CREATE TABLE IF NOT EXISTS fact_evidence (
					claim_id     TEXT NOT NULL,
					evidence_type TEXT NOT NULL,
					evidence_id   TEXT NOT NULL,
					stance        TEXT NOT NULL DEFAULT 'support',
					weight        REAL NOT NULL DEFAULT 1.0,
					observed_at   TEXT NOT NULL,
					metadata      TEXT NOT NULL DEFAULT '{}',
					PRIMARY KEY(claim_id, evidence_type, evidence_id, stance)
				)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_evidence_claim ON fact_evidence(claim_id)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_evidence_src ON fact_evidence(evidence_type, evidence_id)`,
				`CREATE TABLE IF NOT EXISTS fact_transitions (
					transition_id INTEGER PRIMARY KEY AUTOINCREMENT,
					old_claim_id  TEXT,
					new_claim_id  TEXT,
					transition_type TEXT NOT NULL,
					reason        TEXT NOT NULL DEFAULT '',
					evidence_type TEXT NOT NULL DEFAULT '',
					evidence_id   TEXT NOT NULL DEFAULT '',
					created_at    TEXT NOT NULL
				)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_transitions_old ON fact_transitions(old_claim_id, created_at)`,
				`CREATE INDEX IF NOT EXISTS idx_fact_transitions_new ON fact_transitions(new_claim_id, created_at)`,
				`CREATE TABLE IF NOT EXISTS profile_snapshots (
					person_id            TEXT PRIMARY KEY,
					profile_version      INTEGER NOT NULL DEFAULT 1,
					profile_text         TEXT NOT NULL DEFAULT '',
					fact_claim_ids       TEXT NOT NULL DEFAULT '[]',
					evidence_fingerprint TEXT NOT NULL DEFAULT '',
					updated_at           TEXT NOT NULL
				)`,
			}
			for _, s := range stmts {
				if _, err := tx.Exec(s); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
