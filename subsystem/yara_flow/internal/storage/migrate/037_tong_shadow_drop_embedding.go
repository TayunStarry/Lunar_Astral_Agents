package migrate

import "database/sql"

// 移除瞳影旧版"向量化 + 相似度匹配"机制的遗留字段。
// 瞳影功能本身保留（自画像图片与外貌描述仍用于判断"是不是自己"）。
func init() {
	Register(Migration{
		Version:     37,
		Description: "瞳影: 删除自画像表的 embedding 列（旧版向量匹配机制已废弃）",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE tong_shadow_portraits DROP COLUMN embedding`)
			return err
		},
	})
}
