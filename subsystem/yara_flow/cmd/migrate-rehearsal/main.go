package main

import (
	"fmt"
	"os"

	"YaraFlow/internal/storage"

	_ "github.com/mattn/go-sqlite3"
)

// 临时演练入口：只对传入的副本执行完整迁移链，不碰主库。
func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: migrate-rehearsal <db-copy>")
		os.Exit(2)
	}
	if err := storage.Init(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "迁移失败:", err)
		os.Exit(1)
	}
	defer storage.Close()
	var v int
	if err := storage.GetDB().QueryRow("SELECT MAX(version) FROM version").Scan(&v); err != nil {
		fmt.Fprintln(os.Stderr, "读取版本失败:", err)
		os.Exit(1)
	}
	fmt.Println("migrated version:", v)

	// 迁移后对账：新记忆表是否真有数据、旧塔表是否清掉、消息全文索引是否完整。
	db := storage.GetDB()
	for _, q := range []struct{ label, sql string }{
		{"mem_facts", `SELECT COUNT(*) FROM mem_facts`},
		{"mem_episodes", `SELECT COUNT(*) FROM mem_episodes`},
		{"mem_profiles", `SELECT COUNT(*) FROM mem_profiles`},
		{"messages", `SELECT COUNT(*) FROM messages`},
		{"messages_fts", `SELECT COUNT(*) FROM messages_fts`},
		{"legacy_tower_tables", `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('fact_claims','fact_evidence','fact_transitions','profile_snapshots','tower_episodes','tower_meta','distill_cursor')`},
	} {
		var n int
		if err := db.QueryRow(q.sql).Scan(&n); err != nil {
			fmt.Printf("%s: 查询失败: %v\n", q.label, err)
			continue
		}
		fmt.Printf("%s: %d\n", q.label, n)
	}
}
