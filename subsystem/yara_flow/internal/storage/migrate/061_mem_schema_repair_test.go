package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// TestMigration061MemSchema 在临时库上从 version=60 跑到 061，验证：
//   - 版本记账到 61，重复执行幂等；
//   - 锚点列/成员表/产出表补齐；
//   - 单值键双活、区间倒置、成员枚举三类约束真实生效。
func TestMigration061MemSchema(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "mig061.db") + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`CREATE TABLE version (version INTEGER NOT NULL)`); err != nil {
		t.Fatalf("建版本表失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO version VALUES (60)`); err != nil {
		t.Fatalf("写入起始版本失败: %v", err)
	}
	// 真实 v60 库里 psyche_tasks 已由 052 建好；夹具不能只建 version 表。
	createPsycheTasksAtV60(t, db)
	// 071 会给 messages 重建 FTS；真实 v60 库的 messages 由 001 建好，夹具需补上。
	createMessagesForFTS(t, db)
	// mem_facts.source_msg_ids 有"指向真实消息"的约束，事实用例引用的 id=1 必须存在。
	if _, err := db.Exec(`INSERT INTO messages (id, message_id, sender_id, content, timestamp)
		VALUES (1, 'm1', 'u1', '潮水退下去的时候', 1000)`); err != nil {
		t.Fatalf("写入前置消息失败: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("执行迁移 061 失败: %v", err)
	}

	var ver int
	if err := db.QueryRow(`SELECT MAX(version) FROM version`).Scan(&ver); err != nil {
		t.Fatalf("读取版本失败: %v", err)
	}
	// 062/063/064/065 已注册，066/067 随后追加，068 建群外实体表，069/070 补列与清理角色，
	// 071 重建消息 FTS，072 补事实向量列；Migrate 会从 60 一路跑到 78。
	if ver != 81 {
		t.Fatalf("迁移后版本=%d，期望 81（...078 任务缓存用量，079 事实 claim 状态机，080 补建 mem_state，081 合并深度）", ver)
	}

	for _, col := range []string{"evidence_quote", "quote_start", "quote_end", "subject_role", "value_note"} {
		if !hasColumn(t, db, "mem_facts", col) {
			t.Errorf("mem_facts 缺列 %s", col)
		}
	}
	for _, table := range []string{"mem_members", "mem_yield"} {
		if !hasTable(t, db, table) {
			t.Errorf("缺表 %s", table)
		}
	}
	var idx int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='ux_mem_facts_current'`).Scan(&idx); err != nil {
		t.Fatalf("查询索引失败: %v", err)
	}
	if idx == 0 {
		t.Errorf("缺事实 claim 唯一索引 ux_mem_facts_current")
	}

	// 重复执行必须无副作用、不报错。
	if err := Migrate(db); err != nil {
		t.Fatalf("迁移重复执行失败: %v", err)
	}

	factSQL := `INSERT INTO mem_facts
		(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from,
		 first_seen_ts,last_seen_ts,created_at)
		VALUES('p','s','姓名','张三','p','[1]',0.8,100,100,100,100)`
	if _, err := db.Exec(factSQL); err != nil {
		t.Fatalf("写入首条事实失败: %v", err)
	}
	// 不同值现在是合法的“待确认候选”，由运行期状态机决定是否关旧。
	if _, err := db.Exec(`INSERT INTO mem_facts
		(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from,
		 first_seen_ts,last_seen_ts,created_at)
		VALUES('p','s','姓名','李四','p','[1]',0.8,101,101,101,101)`); err != nil {
		t.Fatalf("不同值的候选事实不应被索引拦截: %v", err)
	}
	// 完全相同的活跃值必须被唯一索引拒绝。
	if _, err := db.Exec(factSQL); err == nil {
		t.Errorf("同值重复未被拒绝（约束失效）")
	}
	// valid_from > valid_to：必须被触发器拒绝。
	if _, err := db.Exec(`INSERT INTO mem_facts
		(person_id,scope_id,fact_key,value_text,speaker_id,source_msg_ids,confidence,valid_from,valid_to,
		 first_seen_ts,last_seen_ts,created_at)
		VALUES('p','s','所在地','北京','p','[1]',0.8,200,100,200,200,200)`); err == nil {
		t.Errorf("区间倒置未被拒绝（约束失效）")
	}
	// 成员 role 枚举：必须被 CHECK/触发器拒绝。
	if _, err := db.Exec(`INSERT INTO mem_members(scope_id,person_id,display_name,role,role_source,updated_at)
		VALUES('s','p','x','alien','auto',1)`); err == nil {
		t.Errorf("成员 role 非法未被拒绝（约束失效）")
	}
}

func hasColumn(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			continue
		}
		if name == column {
			return true
		}
	}
	return false
}

func hasTable(t *testing.T, db *sql.DB, table string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// createPsycheTasksAtV60 复刻真实 v60 库的前置状态：psyche_tasks 已由 052 建好，
// 053/054 的详情与工单列也在。066 给这张表加 revision，不能假定它不存在。
// 直接复用迁移自身的 Up，避免手抄 DDL 与实际 schema 漂移。
func createPsycheTasksAtV60(t *testing.T, db *sql.DB) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启前置事务失败: %v", err)
	}
	for _, m := range migrations {
		if m.Version < 52 || m.Version > 54 {
			continue
		}
		if err := m.Up(tx); err != nil {
			tx.Rollback()
			t.Fatalf("复刻 v%d 前置表失败: %v", m.Version, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交前置表失败: %v", err)
	}
}
