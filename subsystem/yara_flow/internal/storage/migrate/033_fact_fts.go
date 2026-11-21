package migrate

import "database/sql"

// FactFTSReady 标记 fact_claims 的 FTS5（trigram 分词）全文检索索引是否可用。
// 由 033 迁移探测；FTS5 模块或 trigram 分词器不可用时为 false，检索侧回退 LIKE。
var FactFTSReady bool

func init() {
	Register(Migration{
		Version:     33,
		Description: "fact_claims 全文检索：FTS5 trigram 分词（中文子串匹配）+ 触发器同步，检索侧降级 LIKE",
		Up: func(tx *sql.Tx) error {
			// trigram 分词器（SQLite ≥3.34）按 3 字符子串索引，支持中文子串匹配；
			// 模块或分词器不可用时整段跳过，检索走 LIKE，不阻断账本功能。
			if _, err := tx.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS fact_claims_fts USING fts5(
				fact_key, value_text,
				content='fact_claims',
				content_rowid='rowid',
				tokenize='trigram'
			)`); err != nil {
				FactFTSReady = false
				return nil
			}

			triggers := []string{
				`CREATE TRIGGER IF NOT EXISTS fact_claims_fts_ai AFTER INSERT ON fact_claims BEGIN
					INSERT INTO fact_claims_fts(rowid, fact_key, value_text)
					VALUES (new.rowid, new.fact_key, new.value_text);
				END`,
				`CREATE TRIGGER IF NOT EXISTS fact_claims_fts_ad AFTER DELETE ON fact_claims BEGIN
					INSERT INTO fact_claims_fts(fact_claims_fts, rowid, fact_key, value_text)
					VALUES ('delete', old.rowid, old.fact_key, old.value_text);
				END`,
				`CREATE TRIGGER IF NOT EXISTS fact_claims_fts_au AFTER UPDATE ON fact_claims BEGIN
					INSERT INTO fact_claims_fts(fact_claims_fts, rowid, fact_key, value_text)
					VALUES ('delete', old.rowid, old.fact_key, old.value_text);
					INSERT INTO fact_claims_fts(rowid, fact_key, value_text)
					VALUES (new.rowid, new.fact_key, new.value_text);
				END`,
			}
			for _, s := range triggers {
				if _, err := tx.Exec(s); err != nil {
					FactFTSReady = false
					return nil
				}
			}

			// 全量回填既有事实
			if _, err := tx.Exec(`INSERT INTO fact_claims_fts(fact_claims_fts) VALUES('rebuild')`); err != nil {
				FactFTSReady = false
				return nil
			}
			FactFTSReady = true
			return nil
		},
	})
}
