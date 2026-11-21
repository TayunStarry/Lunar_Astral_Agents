package migrate

import (
	"database/sql"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// newMessageDB 建一张最小可用的 messages 表，用于验证 FTS 迁移。
func newMessageDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	if _, err := db.Exec(`CREATE TABLE messages (
		id INTEGER PRIMARY KEY,
		content TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '',
		group_id TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (content, sender_name, group_id) VALUES
		('今天的海面特别安静', '小明', 'g1'),
		('我想变成人鱼去看看', '小红', 'g1')`); err != nil {
		t.Fatal(err)
	}
	return db
}

// runMessageFTSMigration 直接执行 071 的 Up，便于验证幂等性。
func runMessageFTSMigration(t *testing.T, db *sql.DB) error {
	t.Helper()
	for _, m := range migrations {
		if m.Version != 71 {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Up(tx); err != nil {
			tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	t.Fatal("找不到 071 迁移")
	return nil
}

func TestMessageFTSMigrationCreatesAllObjects(t *testing.T) {
	db := newMessageDB(t)

	if MessageFTSReady(db) {
		t.Fatal("迁移前不应判定为可用")
	}
	if err := runMessageFTSMigration(t, db); err != nil {
		t.Fatal(err)
	}
	if !MessageFTSReady(db) {
		t.Fatal("迁移后应判定为可用：表 + 三个触发器都在")
	}

	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages_fts`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("回填行数不对：%d，期望 2", rows)
	}
}

// 迁移必须可重复执行：服务升级、回滚重跑都不能因为对象已存在而失败。
func TestMessageFTSMigrationIsIdempotent(t *testing.T) {
	db := newMessageDB(t)
	for i := 0; i < 3; i++ {
		if err := runMessageFTSMigration(t, db); err != nil {
			t.Fatalf("第 %d 次执行失败: %v", i+1, err)
		}
		if !MessageFTSReady(db) {
			t.Fatalf("第 %d 次执行后索引不可用", i+1)
		}
	}
	var rows int
	db.QueryRow(`SELECT COUNT(*) FROM messages_fts`).Scan(&rows)
	if rows != 2 {
		t.Fatalf("重复执行后回填行数不对：%d，期望 2", rows)
	}
}

// 可用性必须来自库结构本身：缺一个触发器就应判定不可用，
// 否则新消息不进索引，搜索会静默少结果。
func TestMessageFTSReadyDetectsMissingTrigger(t *testing.T) {
	db := newMessageDB(t)
	if err := runMessageFTSMigration(t, db); err != nil {
		t.Fatal(err)
	}
	if !MessageFTSReady(db) {
		t.Fatal("前置条件不成立")
	}
	if _, err := db.Exec(`DROP TRIGGER messages_au`); err != nil {
		t.Fatal(err)
	}
	if MessageFTSReady(db) {
		t.Fatal("缺 messages_au 时不应判定为可用")
	}
}

// 索引随写入同步：新消息必须立刻可搜到。
func TestMessageFTSTriggerSyncsInsert(t *testing.T) {
	db := newMessageDB(t)
	if err := runMessageFTSMigration(t, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (content, sender_name, group_id) VALUES ('潮水退下去的时候', '小明', 'g1')`); err != nil {
		t.Fatal(err)
	}
	// trigram 按 3 字符子串匹配，用 4 字词验证。
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH ?`, `"潮水退下"`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("新插入的消息应被索引，命中 %d 条", n)
	}
}

// ---------- 迁移号复用修复的三条升级路径 ----------

// openUpgradeDB 建一个文件库：完整迁移链（含事务与版本记账）只能在文件库上跑。
func openUpgradeDB(t *testing.T, name string) *sql.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), name) + "?_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

// applyUpTo 顺序执行版本 <= maxVersion 的 Up，模拟"这些历史版本均已应用"的库。
// 模拟老库时不能只写 version 表：后续迁移依赖前置迁移建好的表，必须真跑一遍。
func applyUpTo(t *testing.T, db *sql.DB, maxVersion int) {
	t.Helper()
	ordered := append([]Migration(nil), migrations...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Version < ordered[j].Version })
	for _, m := range ordered {
		if m.Version > maxVersion {
			return
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("迁移 v%d 开启事务失败: %v", m.Version, err)
		}
		if err := m.Up(tx); err != nil {
			tx.Rollback()
			t.Fatalf("执行迁移 v%d 失败: %v", m.Version, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交迁移 v%d 失败: %v", m.Version, err)
		}
	}
}

// markVersion 把版本表写成单行指定版本，复刻历史库的记账状态。
func markVersion(t *testing.T, db *sql.DB, v int) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS version (version INTEGER NOT NULL)`); err != nil {
		t.Fatalf("建版本表失败: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM version`); err != nil {
		t.Fatalf("清理版本记录失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO version VALUES (?)`, v); err != nil {
		t.Fatalf("写版本 %d 失败: %v", v, err)
	}
}

// createMessagesForFTS 给"只跑部分迁移"的测试夹具补一张最小 messages 表。
// 真实库由 001 建表；夹具从 v60 起跑时若没有这张表，071 的 FTS 会因缺表失败。
func createMessagesForFTS(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY,
		message_id TEXT NOT NULL DEFAULT '',
		sender_id TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '',
		group_id TEXT NOT NULL DEFAULT '',
		timestamp INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatalf("建 messages 表失败: %v", err)
	}
}

// createTrigramFTSFixture 复刻"新 056 已应用"的现场：trigram 索引 + 三个同步触发器。
func createTrigramFTSFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	stmts := []string{
		// 006 已建过 unicode61 版，新 056 当年也是先删后建。
		`DROP TRIGGER IF EXISTS messages_ai`,
		`DROP TRIGGER IF EXISTS messages_ad`,
		`DROP TRIGGER IF EXISTS messages_au`,
		`DROP TABLE IF EXISTS messages_fts`,
		`CREATE VIRTUAL TABLE messages_fts USING fts5(
			content, sender_name, group_id,
			content='messages', content_rowid='id', tokenize='trigram')`,
		`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
			INSERT INTO messages_fts(rowid, content, sender_name, group_id)
			VALUES (new.id, new.content, new.sender_name, new.group_id);
		END`,
		`CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
			INSERT INTO messages_fts(messages_fts, rowid, content, sender_name, group_id)
			VALUES ('delete', old.id, old.content, old.sender_name, old.group_id);
		END`,
		`CREATE TRIGGER messages_au AFTER UPDATE ON messages BEGIN
			INSERT INTO messages_fts(messages_fts, rowid, content, sender_name, group_id)
			VALUES ('delete', old.id, old.content, old.sender_name, old.group_id);
			INSERT INTO messages_fts(rowid, content, sender_name, group_id)
			VALUES (new.id, new.content, new.sender_name, new.group_id);
		END`,
		`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("复刻新 056 的 FTS 现场失败: %v", err)
		}
	}
}

// assertVersionAndFTS 校验迁移已推进到最新版本，且索引是 trigram 版并可用。
func assertVersionAndFTS(t *testing.T, db *sql.DB, wantVersion int) {
	t.Helper()
	var ver int
	if err := db.QueryRow(`SELECT MAX(version) FROM version`).Scan(&ver); err != nil {
		t.Fatalf("读取版本失败: %v", err)
	}
	if ver != wantVersion {
		t.Fatalf("迁移后版本=%d，期望 %d", ver, wantVersion)
	}
	if !MessageFTSReady(db) {
		t.Fatal("迁移后 messages FTS 不可用（表或触发器缺失）")
	}
	var ddl string
	if err := db.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master
		WHERE type='table' AND name='messages_fts'`).Scan(&ddl); err != nil {
		t.Fatalf("读取 FTS 定义失败: %v", err)
	}
	if !strings.Contains(strings.ToLower(ddl), "trigram") {
		t.Fatalf("FTS 未使用 trigram 分词器: %q", ddl)
	}
}

// assertMessageSearchable 断言历史消息在升级后仍能被 trigram 子串命中。
func assertMessageSearchable(t *testing.T, db *sql.DB, phrase string) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH ?`, `"`+phrase+`"`).Scan(&n); err != nil {
		t.Fatalf("检索 %q 失败: %v", phrase, err)
	}
	if n != 1 {
		t.Fatalf("检索 %q 命中 %d 条，期望 1", phrase, n)
	}
}

// 迁移版本号必须全局唯一：复用会让老库跳过新迁移，索引/表就永远建不出来。
func TestMigrationVersionsUnique(t *testing.T) {
	seen := make(map[int]string, len(migrations))
	for _, m := range migrations {
		if prev, ok := seen[m.Version]; ok {
			t.Fatalf("迁移版本 %d 被复用：%q 与 %q", m.Version, prev, m.Description)
		}
		seen[m.Version] = m.Description
	}
	if _, ok := seen[71]; !ok {
		t.Fatal("messages FTS 迁移应占用当前末尾之后的 071")
	}
}

// 路径一：全新空库从头迁移。
func TestMessageFTSFreshMigrate(t *testing.T) {
	db := openUpgradeDB(t, "fresh.db")
	if err := Migrate(db); err != nil {
		t.Fatalf("空库全量迁移失败: %v", err)
	}
	assertVersionAndFTS(t, db, 81)
}

// 路径二：跑过旧 056（emotion_timeline）的库升级。
// 旧 056 没碰 FTS，messages_fts 仍是 006 建的 unicode61 版；改号后 071 必须被调度到，
// 并把索引重建为 trigram，同时把历史消息回填进去。
func TestMessageFTSUpgradeFromLegacyEmotion056(t *testing.T) {
	db := openUpgradeDB(t, "legacy-056.db")
	applyUpTo(t, db, 55)

	var ddl string
	if err := db.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master
		WHERE type='table' AND name='messages_fts'`).Scan(&ddl); err != nil {
		t.Fatalf("读取 006 建的 FTS 失败: %v", err)
	}
	if strings.Contains(strings.ToLower(ddl), "trigram") {
		t.Fatalf("前置条件不成立：006 应建 unicode61 版，实际 %q", ddl)
	}

	if _, err := db.Exec(`INSERT INTO messages (message_id, sender_id, content, sender_name, group_id, timestamp)
		VALUES ('m1', 'u1', '潮水退下去的时候', '小明', 'g1', 1000)`); err != nil {
		t.Fatalf("写入历史消息失败: %v", err)
	}
	markVersion(t, db, 56) // 旧 056（emotion_timeline）已应用

	if err := Migrate(db); err != nil {
		t.Fatalf("从旧 056 升级失败: %v", err)
	}
	assertVersionAndFTS(t, db, 81)
	assertMessageSearchable(t, db, "潮水退下")
}

// 路径三：跑过新 056（message_fts）的库升级。
// 这些库已有 trigram 索引与触发器，071 重跑必须幂等：不报错、不重复回填、不丢历史。
func TestMessageFTSUpgradeFromNew056(t *testing.T) {
	db := openUpgradeDB(t, "new-056.db")
	applyUpTo(t, db, 55)
	if _, err := db.Exec(`INSERT INTO messages (message_id, sender_id, content, sender_name, group_id, timestamp)
		VALUES ('m1', 'u1', '潮水退下去的时候', '小明', 'g1', 1000)`); err != nil {
		t.Fatalf("写入历史消息失败: %v", err)
	}
	createTrigramFTSFixture(t, db)
	markVersion(t, db, 56) // 新 056（message_fts）已应用

	if err := Migrate(db); err != nil {
		t.Fatalf("从新 056 升级失败: %v", err)
	}
	assertVersionAndFTS(t, db, 81)
	assertMessageSearchable(t, db, "潮水退下")

	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages_fts`).Scan(&rows); err != nil {
		t.Fatalf("统计索引行失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("重跑后索引行数=%d，期望 1（不得重复回填）", rows)
	}
}
