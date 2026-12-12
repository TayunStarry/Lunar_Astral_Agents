package kvcache

// schema.go KV 目录库的建表与版本校验。
//
// 版本语义：整库只有一个 schema 版本，写进 meta.schema_version。版本不符时
// 直接报错，由外部一次性脚本处理迁移，主代码不留兼容分支、不补列、不做字段别名。

import (
	"database/sql"
	"fmt"
	"strconv"
	"time"
)

// schemaVersion 当前 DDL 版本。加表/改列即 +1，并同步 schemaDDL。
const schemaVersion = 2

// schemaDDL 的三张表：
//   - meta      版本与创建时间；
//   - kv_model  每个模型指纹（原生侧 owner）一行水位，内存层与 SSD 层分列；
//   - kv_event  观测到的存 / 取 / 淘汰事件流水，按时间追加。
//
// 块本身的索引在原生侧 manifest 里（cpp/kvstore 的 disk 命名空间），目录库只记
// 每层用了多少——存删决策不经过 SQL，SQL 坏了不影响推理。
const schemaDDL = `
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS kv_model (
    owner        TEXT PRIMARY KEY,
    entries      INTEGER NOT NULL DEFAULT 0,
    bytes        INTEGER NOT NULL DEFAULT 0,
    disk_entries INTEGER NOT NULL DEFAULT 0,
    disk_bytes   INTEGER NOT NULL DEFAULT 0,
    present      INTEGER NOT NULL DEFAULT 1,
    updated_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS kv_event (
    id    INTEGER PRIMARY KEY AUTOINCREMENT,
    at    INTEGER NOT NULL,
    kind  TEXT    NOT NULL,
    count INTEGER NOT NULL,
    mb    REAL    NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_kv_event_at ON kv_event(at);
`

// ensureSchema 建表并校验版本；返回是否为新建库。
func ensureSchema(db *sql.DB) (bool, error) {
	if _, err := db.Exec(schemaDDL); err != nil {
		return false, fmt.Errorf("建 KV 目录表失败: %w", err)
	}
	var current string
	err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&current)
	switch {
	case err == sql.ErrNoRows:
		now := strconv.FormatInt(time.Now().Unix(), 10)
		if _, err := db.Exec(
			`INSERT INTO meta(key, value) VALUES ('schema_version', ?), ('created_at', ?)`,
			strconv.Itoa(schemaVersion), now,
		); err != nil {
			return false, fmt.Errorf("写入 KV 目录版本失败: %w", err)
		}
		return true, nil
	case err != nil:
		return false, fmt.Errorf("读取 KV 目录版本失败: %w", err)
	}
	if current != strconv.Itoa(schemaVersion) {
		return false, fmt.Errorf("KV 目录版本不符: 库为 %s，本程序要求 %d", current, schemaVersion)
	}
	return false, nil
}
