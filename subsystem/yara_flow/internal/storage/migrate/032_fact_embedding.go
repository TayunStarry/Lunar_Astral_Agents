package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     32,
		Description: "fact_claims 增加 embedding 列（事实向量化，供双路召回；JSON float32 数组，可空）",
		Up: func(tx *sql.Tx) error {
			var has int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('fact_claims') WHERE name='embedding'`).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.Exec(`ALTER TABLE fact_claims ADD COLUMN embedding TEXT`); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
