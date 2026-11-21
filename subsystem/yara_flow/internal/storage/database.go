package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"YaraFlow/internal/paths"
	"YaraFlow/internal/storage/migrate"

	_ "github.com/mattn/go-sqlite3"
)

var db *sql.DB
var dbPath string

// openDatabase 打开数据库并验证连接。
// 程序内重启时新进程可能和还没完全退出的旧进程同时访问同一个 SQLite 文件，
// Windows 会报 "disk I/O error ... user-mapped section open"，这里短暂重试等旧进程释放文件。
func openDatabase(path string) (*sql.DB, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := sql.Open("sqlite3", path+"?_busy_timeout=10000&_journal_mode=WAL")
		if err == nil {
			// WAL 模式支持并发读、单写。放开到多连接，避免某个慢/挂起的数据库操作占住唯一连接时，
			// 把所有群的消息入库、用户名查询全部排队串行，进而"一个群卡、连累其他群"。
			// 写入冲突由 _busy_timeout=10s 兜底（等待后返回 BUSY，不无限死等）。
			conn.SetMaxOpenConns(4)
			if err = conn.Ping(); err == nil {
				return conn, nil
			}
			conn.Close()
		}

		if !isTransientDBError(err) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// isTransientDBError 判断是否为重启/并发场景下可重试的临时数据库错误
func isTransientDBError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "disk i/o error") ||
		strings.Contains(msg, "user-mapped section") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "busy")
}

func Init(dbPathArg string) error {
	if dbPathArg == "" {
		dbPathArg = paths.Join("data", "yaraflow.db")
	}

	dir := filepath.Dir(dbPathArg)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建数据库目录失败: %w", err)
	}

	dbPath = dbPathArg

	var err error
	db, err = openDatabase(dbPath)
	if err != nil {
		return fmt.Errorf("测试SQLite连接失败: %w", err)
	}

	_, err = db.Exec("PRAGMA journal_mode=WAL")
	if err != nil {
		return fmt.Errorf("设置WAL模式失败: %w", err)
	}

	_, err = db.Exec("PRAGMA synchronous=NORMAL")
	if err != nil {
		return fmt.Errorf("设置同步模式失败: %w", err)
	}

	if err := migrate.Migrate(db); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}

	return nil
}

func GetDB() *sql.DB {
	return db
}

func GetDBPath() string {
	return dbPath
}

func Close() {
	if db != nil {
		db.Close()
	}
}
