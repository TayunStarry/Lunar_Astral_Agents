package migrate

import (
	"database/sql"
	"strings"
)

// MessageFTSReady 判断 messages 的全文索引是否真实可用。
//
// 必须同时满足四件事才算可用：FTS 表存在、三个同步触发器存在。
// 缺表时 MATCH 会直接报 no such table；缺触发器时新消息不进索引，
// 搜索结果会静默变少——后者比报错更难发现。
//
// 这里每次查 sqlite_master，而不是用进程内变量：006 迁移当初把可用性
// 记在包级 bool 上，进程一重启就回到 false，于是搜索永久退化成 LIKE 全表扫描。
func MessageFTSReady(db *sql.DB) bool {
	if db == nil {
		return false
	}
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE (type='table' AND name='messages_fts')
		   OR (type='trigger' AND name IN ('messages_ai','messages_ad','messages_au'))`).Scan(&n)
	return err == nil && n == 4
}

// ftsUnavailable 判断错误是不是"这台机器上的 SQLite 没有 FTS5 / trigram"。
// 这类环境问题允许跳过建索引（检索侧会降级 LIKE）；其它错误必须冒泡，
// 否则索引建失败会被当成环境不支持，悄悄退回全表扫描。
func ftsUnavailable(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such module: fts5") ||
		strings.Contains(msg, "no such tokenizer") ||
		strings.Contains(msg, "unknown tokenizer")
}

func init() {
	Register(Migration{
		Version:     71,
		Description: "messages 全文检索：补齐 FTS5 trigram 索引与同步触发器（迁移号复用修复，可重复执行）",
		Up: func(tx *sql.Tx) error {
			// 旧库可能由 006 建过 unicode61 版的 messages_fts（连续中文整段算一个 token，
			// 中文词永远命中不了），也可能整表缺失。索引是派生数据，统一按 trigram 重建。
			var existing string
			_ = tx.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master
				WHERE type='table' AND name='messages_fts'`).Scan(&existing)
			if existing != "" && !strings.Contains(strings.ToLower(existing), "trigram") {
				for _, s := range []string{
					`DROP TRIGGER IF EXISTS messages_ai`,
					`DROP TRIGGER IF EXISTS messages_ad`,
					`DROP TRIGGER IF EXISTS messages_au`,
					`DROP TABLE IF EXISTS messages_fts`,
				} {
					if _, err := tx.Exec(s); err != nil {
						return err
					}
				}
			}

			// trigram 分词器（SQLite ≥3.34）按 3 字符子串索引，支持中文子串匹配。
			// 模块或分词器不可用时整段跳过：检索侧会按 MessageFTSReady 自动降级 LIKE。
			if _, err := tx.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
				content,
				sender_name,
				group_id,
				content='messages',
				content_rowid='id',
				tokenize='trigram'
			)`); err != nil {
				if ftsUnavailable(err) {
					return nil
				}
				return err
			}

			triggers := []string{
				`CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
					INSERT INTO messages_fts(rowid, content, sender_name, group_id)
					VALUES (new.id, new.content, new.sender_name, new.group_id);
				END`,
				`CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
					INSERT INTO messages_fts(messages_fts, rowid, content, sender_name, group_id)
					VALUES ('delete', old.id, old.content, old.sender_name, old.group_id);
				END`,
				`CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE ON messages BEGIN
					INSERT INTO messages_fts(messages_fts, rowid, content, sender_name, group_id)
					VALUES ('delete', old.id, old.content, old.sender_name, old.group_id);
					INSERT INTO messages_fts(rowid, content, sender_name, group_id)
					VALUES (new.id, new.content, new.sender_name, new.group_id);
				END`,
			}
			for _, s := range triggers {
				if _, err := tx.Exec(s); err != nil {
					return err
				}
			}

			// 全量回填。对已同步过的索引重跑只是重写一遍，代价可接受且结果一致。
			if _, err := tx.Exec(`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`); err != nil {
				return err
			}
			return nil
		},
	})
}
