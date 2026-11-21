package migrate

import "database/sql"

func init() {
	Register(Migration{
		Version:     75,
		Description: "agent_events：统一事件日志（只追加；影子写入，暂不接生产读路径）",
		Up:          createAgentEvents,
	})
}

// createAgentEvents 建事件日志表。
//
// 一条事件只描述"发生了什么"：哪个会话、什么类型、什么时候、载荷是什么。
// 投影（上下文、时间线、排障视图）以后都从这里读，不再各自维护消息数组。
func createAgentEvents(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS agent_events (
		seq        INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL DEFAULT '',
		type       TEXT NOT NULL,
		payload    TEXT NOT NULL DEFAULT '{}',
		created_at INTEGER NOT NULL
	)`); err != nil {
		return err
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_agent_events_session
		ON agent_events(session_id, seq)`)
	return err
}
