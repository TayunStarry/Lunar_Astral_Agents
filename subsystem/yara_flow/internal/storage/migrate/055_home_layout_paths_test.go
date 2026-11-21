package migrate

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestMigrateTaskPaths(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE psyche_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			origin TEXT NOT NULL DEFAULT '',
			brief TEXT NOT NULL DEFAULT '',
			artifacts TEXT NOT NULL DEFAULT '',
			acceptance TEXT NOT NULL DEFAULT '',
			verdict TEXT NOT NULL DEFAULT ''
		)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO psyche_tasks (origin, brief, artifacts, acceptance, verdict) VALUES (?,?,?,?,?)`,
		"psyche",
		`{"objective":"补完","project_dir":"projects/情感分析Bot-6","outputs":["projects/情感分析Bot-6/src/a.js"],"inputs":["notes/框架.md"]}`,
		`["projects/情感分析Bot-6/src/a.js"]`,
		`{"deliverables":["projects/情感分析Bot-6/src/a.js"],"inputs":["notes/框架.md"]}`,
		`{"deliverable":"projects/情感分析Bot-6/src/a.js","artifacts":["projects/情感分析Bot-6/src/a.js"],"missing":["notes/待补.md"]}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO psyche_tasks (origin, brief, artifacts, acceptance, verdict) VALUES (?,?,?,?,?)`,
		"chat",
		`{"objective":"写摘要"}`,
		`["tasks/14/log_summary.md","tmp/分享包-14.zip"]`,
		`{"deliverables":["log_summary.md"]}`,
		`{"deliverable":"tasks/14/log_summary.md","artifacts":["tasks/14/log_summary.md"]}`,
	); err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateTaskPaths(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var brief, artifacts, acceptance, verdict string
	if err := db.QueryRow(`SELECT brief, artifacts, acceptance, verdict FROM psyche_tasks WHERE origin='psyche'`).
		Scan(&brief, &artifacts, &acceptance, &verdict); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(brief, "life/projects/情感分析Bot-6") || !strings.Contains(artifacts, "life/projects/情感分析Bot-6") {
		t.Fatalf("心灵项目路径应迁到 life/projects:\n%s\n%s", brief, artifacts)
	}
	if !strings.Contains(brief, "life/notes/框架.md") || !strings.Contains(acceptance, "life/notes/框架.md") {
		t.Fatalf("心灵输入路径应迁到 life/notes:\n%s\n%s", brief, acceptance)
	}
	if !strings.Contains(verdict, "life/notes/待补.md") {
		t.Fatalf("missing 也应迁移: %s", verdict)
	}

	if err := db.QueryRow(`SELECT artifacts, verdict FROM psyche_tasks WHERE origin='chat'`).
		Scan(&artifacts, &verdict); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"office/tasks/14/log_summary.md", "office/tmp/分享包-14.zip"} {
		if !strings.Contains(artifacts, want) {
			t.Fatalf("群任务路径应迁到 office/，want %s: %s", want, artifacts)
		}
	}
	if !strings.Contains(verdict, "office/tasks/14/log_summary.md") {
		t.Fatalf("群任务 verdict 也应迁移: %s", verdict)
	}
}
