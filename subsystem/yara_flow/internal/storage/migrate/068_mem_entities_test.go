package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// TestMigration068MemEntities 全新空库能建表，二次执行不报错（幂等），并真实拦住同 scope 重复实体。
func TestMigration068MemEntities(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "mig068.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var target *Migration
	for i := range migrations {
		if migrations[i].Version == 68 {
			target = &migrations[i]
		}
	}
	if target == nil {
		t.Fatal("迁移 068 未注册")
	}

	for round := 0; round < 2; round++ {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("第 %d 次开启事务失败: %v", round+1, err)
		}
		if err := target.Up(tx); err != nil {
			tx.Rollback()
			t.Fatalf("第 %d 次执行迁移 068 失败: %v", round+1, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("第 %d 次提交失败: %v", round+1, err)
		}
	}

	if !hasTable(t, db, "mem_entities") {
		t.Fatal("空库未建出 mem_entities")
	}
	if !hasIndex(t, db, "ix_mem_entities_name") {
		t.Fatal("缺索引 ix_mem_entities_name")
	}

	ins := `INSERT INTO mem_entities(scope_id,entity_id,name,name_raw,first_msg_id,first_speaker_id,msg_ids,speaker_ids,evidence_quote,created_at,updated_at)
		VALUES('group:90000001','ext:abc','阁主','阁主',1,'10000002','[1]','["10000002"]','阁主你再不说我们就当默认了',1,1)`
	if _, err := db.Exec(ins); err != nil {
		t.Fatalf("首次写入实体失败: %v", err)
	}
	if _, err := db.Exec(ins); err == nil {
		t.Fatal("同 scope 同 entity_id 重复写入未被拒绝")
	}
}

func hasIndex(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
