package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     15,
		Description: "消息表: 新增 platform_message_id 字段，用于通过QQ平台消息ID查找消息",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE messages ADD COLUMN platform_message_id TEXT DEFAULT ''`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_platform_msg_id ON messages(platform_message_id)`)
			return err
		},
	})
}
