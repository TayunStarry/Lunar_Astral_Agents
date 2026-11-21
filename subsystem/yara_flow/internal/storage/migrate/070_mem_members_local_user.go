package migrate

import "database/sql"

// 070 清理 local_user 的过期自动角色。
// 背景：local_user 曾在旧的记忆抽取入口里被当作测试控制台，
// mem_members 因此存下 role=system / role_source=auto 的推导结果；
// 解除 deny 后该行会持续压住真人判定，需要一次性清掉，让下一批消息按 auto 重新推导。
// 幂等：重复执行不会命中已重新推导的 human 行（role_source 仍为 auto 但 role=human）。
func init() {
	Register(Migration{
		Version:     70,
		Description: "清理 local_user 过期 system 自动角色",
		Up: func(tx *sql.Tx) error {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='mem_members'`).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return nil
			}
			_, err := tx.Exec(`DELETE FROM mem_members
				WHERE person_id='local_user' AND role='system' AND role_source='auto'`)
			return err
		},
	})
}
