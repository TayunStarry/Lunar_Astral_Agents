package kvcache

// open.go 运行时侧唯一的 SQLite 打开实现。
//
// 统一推理运行时不允许 import 宿主（LunarHarness）的任何包，因此不能复用
// engine/dbopen；DSN 参数、连接池与父目录创建只在本文件处理，与宿主的
// 口径保持一致（busy_timeout=10s + journal_mode=WAL）。

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"

	_ "github.com/mattn/go-sqlite3"
)

const (
	// busyTimeoutMS 忙等超时：目录写入与推理线程的观测读并发，不能立刻报 SQLITE_BUSY。
	busyTimeoutMS = 10000
	// journalMode 日志模式：WAL 让「读水位」不阻塞「写事件」。
	journalMode = "WAL"
)

// openCatalog 打开（必要时创建）目录库。单连接：写入点只有后台轮询，
// 读方也在同一进程，多连接只会多出 WAL 写锁竞争。
func openCatalog(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := path + "?_busy_timeout=" + strconv.Itoa(busyTimeoutMS) + "&_journal_mode=" + journalMode
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}
