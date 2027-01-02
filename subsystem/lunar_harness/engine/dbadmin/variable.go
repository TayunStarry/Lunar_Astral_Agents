package dbadmin

// variable.go 独立数据库管理模块的常量。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/database"
)

const (
	// DatabaseDirName 数据库目录名（相对 LocalDir）
	DatabaseDirName = database.RootDirName
	// Module 日志模块名
	Module = "数据库"
	// defaultPageSize 行数据默认每页条数
	defaultPageSize = 100
	// maxPageSize 行数据单页上限
	maxPageSize = 500
	// maxQueryRows SQL 查询单次返回的最大行数
	maxQueryRows = 500
	// maxCellBytes 二进制单元格转为十六进制时的最大展示字节数
	maxCellBytes = 128
	// queryTimeout 单条 SQL 的最长执行时间
	queryTimeout = 30 * time.Second
)

// dbExtensions 允许管理的数据库扩展名。
var dbExtensions = map[string]bool{
	".db": true, ".sqlite": true, ".sqlite3": true,
}

// 语句类型。
const (
	// queryKindRead 只读查询
	queryKindRead = "read"
	// queryKindWrite 行级写操作
	queryKindWrite = "write"
)

// writeSQLWords 允许在 SQL 控制台执行的行级写语句。
var writeSQLWords = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true,
}

// ddlSQLWords 结构变更与事务控制关键字：SQL 控制台一律拒绝。
var ddlSQLWords = map[string]bool{
	"CREATE": true, "ALTER": true, "DROP": true, "VACUUM": true,
	"ATTACH": true, "DETACH": true, "REINDEX": true, "ANALYZE": true,
	"TRIGGER": true, "BEGIN": true, "COMMIT": true, "ROLLBACK": true,
	"SAVEPOINT": true, "RELEASE": true,
}
