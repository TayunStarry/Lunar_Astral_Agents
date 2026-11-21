package knowledge

// entry.go 知识条目通道（月华 knowledge 存储复用）与表定位。
//
// 上层按「逻辑表名」读写二元组条目；内建表按 knowledgeBuiltinTables 路由到各自领域库，
// 其余落通用知识库 knowledge.db。

import (
	"database/sql"
	"fmt"
	"strings"
)

// LoadEntries 读取指定逻辑表的全部条目（月华 knowledge 存储通道）。
// 条目格式 [key, text][]，按 rowid 稳定排序；表不存在时返回空数组。
// 内建表按 knowledgeBuiltinTables 路由到 media / text / character 库，其余落 knowledge.db。
func LoadEntries(table string) ([][]string, error) {
	if !knowledgeValidName.MatchString(table) {
		return nil, fmt.Errorf("无效的知识库表名: %q", table)
	}
	target, err := tableTarget(table)
	if err != nil {
		return nil, err
	}
	rows, err := target.Query("SELECT key, value FROM " + table + " ORDER BY rowid")
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return [][]string{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	entries := [][]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		entries = append(entries, []string{k, v})
	}
	return entries, rows.Err()
}

// Value 读取指定逻辑表中某个 key 的值（不存在返回空串）。
// 仅供内部按已知键回查（如视频摘要按 URL / BV 号），不暴露给模型的任意查询通道。
func Value(table, key string) string {
	if !knowledgeValidName.MatchString(table) || strings.TrimSpace(key) == "" {
		return ""
	}
	target, err := tableTarget(table)
	if err != nil {
		return ""
	}
	var value string
	if err := target.QueryRow("SELECT value FROM "+table+" WHERE key = ?", key).Scan(&value); err != nil {
		return ""
	}
	return value
}

// ReplaceEntries 以「全表替换」语义写入指定逻辑表（月华 knowledge 存储通道）。
// 事务内：建表（幂等）→ 清空 → 逐条插入；任一步失败整体回滚。
func ReplaceEntries(table string, entries [][]string) error {
	if !knowledgeValidName.MatchString(table) {
		return fmt.Errorf("无效的知识库表名: %q", table)
	}
	target, err := tableTarget(table)
	if err != nil {
		return err
	}
	tx, err := target.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS " + table + " (key TEXT PRIMARY KEY, value TEXT)"); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec("DELETE FROM " + table); err != nil {
		_ = tx.Rollback()
		return err
	}
	stmt, err := tx.Prepare("INSERT OR REPLACE INTO " + table + " (key, value) VALUES (?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, pair := range entries {
		if len(pair) == 0 {
			continue
		}
		key := pair[0]
		val := ""
		if len(pair) >= 2 {
			val = pair[1]
		}
		if _, err := stmt.Exec(key, val); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// tableTarget 返回逻辑表实际落库的连接。
func tableTarget(table string) (*sql.DB, error) {
	if domain, ok := knowledgeBuiltinTables[table]; ok {
		return domain.open()
	}
	if err := ensure(); err != nil {
		return nil, err
	}
	return store.db, nil
}

// TableExists 判断库内是否存在指定表。
func TableExists(handle *sql.DB, table string) (bool, error) {
	if handle == nil {
		return false, nil
	}
	var n int
	err := handle.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
