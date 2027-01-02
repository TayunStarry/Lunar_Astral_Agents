package dbadmin

// dbadmin_test.go 独立数据库管理模块的核心路径：
// 文件发现、表结构、主键 / rowid 行定位、行级增删改与 SQL 安全分类。

import (
	"context"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/dbopen"
)

func newTestDatabase(t *testing.T) string {
	t.Helper()
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	conn, err := dbopen.Open(database.PathFor(config.LocalDir, "test.db"), dbopen.Options{CreateDir: true, MaxOpenConns: 1})
	if err != nil {
		t.Fatalf("创建测试数据库失败: %v", err)
	}
	defer conn.Close()
	statements := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			age INTEGER,
			note TEXT DEFAULT ''
		)`,
		`CREATE TABLE notes (msg TEXT)`,
		`CREATE VIEW user_names AS SELECT id, name FROM users`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatalf("执行建表语句失败: %v", err)
		}
	}
	return database.RelFor("test.db")
}

func TestListAndSchema(t *testing.T) {
	rel := newTestDatabase(t)
	files, err := listDatabaseFiles()
	if err != nil {
		t.Fatalf("列出数据库失败: %v", err)
	}
	if len(files) != 1 || files[0].Path != rel {
		t.Fatalf("数据库文件列表不符: %+v", files)
	}
	if files[0].Tables != 2 || files[0].Views != 1 {
		t.Fatalf("表/视图数量不符: %+v", files[0])
	}

	full, err := resolveDBPath(rel)
	if err != nil {
		t.Fatalf("解析数据库路径失败: %v", err)
	}
	conn, err := openDBReadOnly(full)
	if err != nil {
		t.Fatalf("只读打开失败: %v", err)
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, "users")
	if err != nil {
		t.Fatalf("读取表结构失败: %v", err)
	}
	if len(schema.KeyColumns) != 1 || schema.KeyColumns[0] != "id" || !schema.Writable {
		t.Fatalf("users 主键信息不符: %+v", schema)
	}
	notes, err := loadTableSchema(conn, "notes")
	if err != nil {
		t.Fatalf("读取 notes 结构失败: %v", err)
	}
	if !notes.RowIDKey || !notes.Writable {
		t.Fatalf("无主键表应回退 rowid: %+v", notes)
	}
	view, err := loadTableSchema(conn, "user_names")
	if err != nil {
		t.Fatalf("读取视图结构失败: %v", err)
	}
	if view.Writable {
		t.Fatalf("视图不应可写: %+v", view)
	}
}

func TestRowCRUDWithPrimaryKey(t *testing.T) {
	rel := newTestDatabase(t)
	full, _ := resolveDBPath(rel)
	ctx := context.Background()

	affected, lastID, err := InsertRow(ctx, full, "users", map[string]any{"name": "月华", "age": "18"})
	if err != nil {
		t.Fatalf("新增行失败: %v", err)
	}
	if affected != 1 || lastID <= 0 {
		t.Fatalf("新增回执不符: affected=%d lastID=%d", affected, lastID)
	}

	page, err := ReadRows(ctx, full, "users", 0, 100, "", "asc")
	if err != nil {
		t.Fatalf("读取行失败: %v", err)
	}
	if page.Total != 1 || len(page.Rows) != 1 || len(page.Keys) != 1 {
		t.Fatalf("行数据不符: %+v", page)
	}
	key := page.Keys[0]
	if _, ok := key["id"]; !ok {
		t.Fatalf("缺少主键定位键: %+v", key)
	}

	if affected, err = UpdateRow(ctx, full, "users", key, map[string]any{"name": "琉璃"}); err != nil {
		t.Fatalf("更新行失败: %v", err)
	}
	if affected != 1 {
		t.Fatalf("更新影响行数不符: %d", affected)
	}
	page, _ = ReadRows(ctx, full, "users", 0, 100, "", "asc")
	if got := page.Rows[0][1]; got != "琉璃" {
		t.Fatalf("更新未生效: %v", page.Rows[0])
	}

	if affected, err = DeleteRow(ctx, full, "users", key); err != nil {
		t.Fatalf("删除行失败: %v", err)
	}
	if affected != 1 {
		t.Fatalf("删除影响行数不符: %d", affected)
	}
	page, _ = ReadRows(ctx, full, "users", 0, 100, "", "asc")
	if page.Total != 0 {
		t.Fatalf("删除后仍有行: %+v", page)
	}
}

func TestRowCRUDWithRowIDFallback(t *testing.T) {
	rel := newTestDatabase(t)
	full, _ := resolveDBPath(rel)
	ctx := context.Background()

	if _, _, err := InsertRow(ctx, full, "notes", map[string]any{"msg": "第一条"}); err != nil {
		t.Fatalf("新增无主键行失败: %v", err)
	}
	page, err := ReadRows(ctx, full, "notes", 0, 100, "", "asc")
	if err != nil {
		t.Fatalf("读取无主键行失败: %v", err)
	}
	if len(page.Keys) != 1 {
		t.Fatalf("无主键表应返回 rowid 键: %+v", page)
	}
	key := page.Keys[0]
	if _, ok := key["rowid"]; !ok {
		t.Fatalf("缺少 rowid 键: %+v", key)
	}
	if affected, err := UpdateRow(ctx, full, "notes", key, map[string]any{"msg": "第二条"}); err != nil || affected != 1 {
		t.Fatalf("按 rowid 更新失败: affected=%d err=%v", affected, err)
	}
	if affected, err := DeleteRow(ctx, full, "notes", key); err != nil || affected != 1 {
		t.Fatalf("按 rowid 删除失败: affected=%d err=%v", affected, err)
	}
}

func TestViewAndValidation(t *testing.T) {
	rel := newTestDatabase(t)
	full, _ := resolveDBPath(rel)
	ctx := context.Background()

	if _, _, err := InsertRow(ctx, full, "user_names", map[string]any{"name": "x"}); err == nil {
		t.Fatal("视图写入必须被拒绝")
	}
	if _, _, err := InsertRow(ctx, full, "users", map[string]any{"age": "18"}); err == nil {
		t.Fatal("缺少非空 name 时应被拒绝")
	}
	if _, _, err := InsertRow(ctx, full, "users", map[string]any{"name": "x", "age": "abc"}); err == nil {
		t.Fatal("INTEGER 列写入非数字应被拒绝")
	}
}

func TestSQLClassificationAndExecution(t *testing.T) {
	rel := newTestDatabase(t)
	full, _ := resolveDBPath(rel)
	ctx := context.Background()

	cases := []struct {
		sql  string
		kind string
		ok   bool
	}{
		{"SELECT * FROM users", queryKindRead, true},
		{"PRAGMA table_info(users)", queryKindRead, true},
		{"UPDATE users SET name = 'x' WHERE id = 1", queryKindWrite, true},
		{"DELETE FROM users WHERE id = 1", queryKindWrite, true},
		{"UPDATE users SET name = 'x'", "", false},
		{"DELETE FROM users", "", false},
		{"DROP TABLE users", "", false},
		{"CREATE TABLE x (id INTEGER)", "", false},
		{"SELECT 1; DELETE FROM users", "", false},
	}
	for _, tc := range cases {
		kind, err := classifySQL(tc.sql)
		if tc.ok && (err != nil || kind != tc.kind) {
			t.Fatalf("%q 分类不符: kind=%q err=%v", tc.sql, kind, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%q 应被拒绝", tc.sql)
		}
	}

	if _, _, err := InsertRow(ctx, full, "users", map[string]any{"name": "月华"}); err != nil {
		t.Fatalf("新增行失败: %v", err)
	}
	result, err := ExecuteQuery(ctx, full, "UPDATE users SET name = '新名字' WHERE name = '月华'")
	if err != nil {
		t.Fatalf("执行写 SQL 失败: %v", err)
	}
	if result.Kind != queryKindWrite || result.Affected != 1 {
		t.Fatalf("写 SQL 结果不符: %+v", result)
	}
	read, err := ExecuteQuery(ctx, full, "SELECT name FROM users")
	if err != nil {
		t.Fatalf("执行读 SQL 失败: %v", err)
	}
	if read.Kind != queryKindRead || read.RowCount != 1 || read.Rows[0][0] != "新名字" {
		t.Fatalf("读 SQL 结果不符: %+v", read)
	}
}

func TestResolveDBPathRejectsTraversal(t *testing.T) {
	newTestDatabase(t)
	if _, err := resolveDBPath("../../secret.db"); err == nil {
		t.Fatal("越界路径必须被拒绝")
	}
	if _, err := resolveDBPath("database/db/../db/test.db"); err != nil {
		t.Fatalf("database/db/../db/test.db 规整后应落在 database/db 内: %v", err)
	}
	if _, err := resolveDBPath("database/not-exists.db"); err == nil {
		t.Fatal("不存在的数据库必须被拒绝")
	}
}
