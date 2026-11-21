package migrate

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestMergeDuplicateWishes(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	if _, err := db.Exec(`
		CREATE TABLE psyche_wishes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'self',
			status TEXT NOT NULL DEFAULT 'active',
			progress TEXT NOT NULL DEFAULT '',
			done_condition TEXT NOT NULL DEFAULT '',
			linked_activity TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`); err != nil {
		t.Fatal(err)
	}

	rows := []struct {
		title, status, progress string
		updated                 int64
	}{
		{"开发一个QQ群消息情感分析与关键词提取Bot插件", "active", "从伪代码到实际代码的转化阶段", 400},
		{"群消息情感分析Bot V1.0", "active", "", 300},
		{"情感分析Bot V1.0核心功能模块", "active", "", 200},
		{"情感分析Bot V1.0 核心模块", "paused", "", 100},
	}
	for _, r := range rows {
		if _, err := db.Exec(`
			INSERT INTO psyche_wishes (title, status, progress, created_at, updated_at)
			VALUES (?,?,?,?,?)`, r.title, r.status, r.progress, r.updated, r.updated); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeDuplicateWishes(tx); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var (
		total   int
		active  int
		dropped int
	)
	_ = db.QueryRow(`SELECT COUNT(*) FROM psyche_wishes`).Scan(&total)
	_ = db.QueryRow(`SELECT COUNT(*) FROM psyche_wishes WHERE status='active'`).Scan(&active)
	_ = db.QueryRow(`SELECT COUNT(*) FROM psyche_wishes WHERE status='dropped'`).Scan(&dropped)
	if total != 4 || active != 1 || dropped != 3 {
		t.Fatalf("合并结果不对: total=%d active=%d dropped=%d", total, active, dropped)
	}

	var title, progress string
	if err := db.QueryRow(`SELECT title, progress FROM psyche_wishes WHERE status='active'`).Scan(&title, &progress); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(title, "开发一个") {
		t.Fatalf("应保留最早的一条，got %q", title)
	}
	if !strings.Contains(progress, "伪代码") {
		t.Fatalf("应保留最新进展，got %q", progress)
	}
}
