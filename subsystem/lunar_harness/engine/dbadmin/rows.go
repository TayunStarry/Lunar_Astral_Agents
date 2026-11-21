package dbadmin

// rows.go 行数据读取与行级增删改。
//
// 更新 / 删除必须携带完整行定位键：显式主键列，或没有主键时的 rowid。
// 视图与 WITHOUT ROWID 且无主键的表只允许读取。

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ReadRows 读取一页行数据。
func ReadRows(ctx context.Context, full, table string, offset, limit int, sortColumn, order string) (RowsResult, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	order = strings.ToLower(strings.TrimSpace(order))
	if order != "desc" {
		order = "asc"
	}
	sortColumn = strings.TrimSpace(sortColumn)

	conn, err := openDBReadOnly(full)
	if err != nil {
		return RowsResult{}, err
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, table)
	if err != nil {
		return RowsResult{}, err
	}
	visible := visibleColumns(schema)
	names := columnNames(visible)
	if sortColumn != "" && !containsString(names, sortColumn) && !(schema.RowIDKey && sortColumn == "rowid") {
		return RowsResult{}, fmt.Errorf("排序列不存在: %s", sortColumn)
	}

	selectSQL := buildSelectSQL(schema, visible)
	orderSQL := buildOrderSQL(schema, sortColumn, order)
	statement := selectSQL + orderSQL + ` LIMIT ? OFFSET ?`
	rows, err := conn.QueryContext(ctx, statement, limit, offset)
	if err != nil {
		return RowsResult{}, fmt.Errorf("读取行数据失败: %w", err)
	}
	defer rows.Close()

	result := RowsResult{
		Columns: names,
		Rows:    make([][]any, 0, limit),
		Keys:    make([]map[string]any, 0, limit),
		Offset:  offset,
		Limit:   limit,
		Sort:    sortColumn,
		Order:   order,
	}
	for rows.Next() {
		values := make([]any, len(visible))
		scan := make([]any, 0, len(visible)+1)
		var rowID any
		if schema.RowIDKey {
			scan = append(scan, &rowID)
		}
		for i := range values {
			scan = append(scan, &values[i])
		}
		if err := rows.Scan(scan...); err != nil {
			return RowsResult{}, fmt.Errorf("读取行数据失败: %w", err)
		}
		normalized := make([]any, len(values))
		for i, value := range values {
			normalized[i] = normalizeDBValue(value)
		}
		result.Rows = append(result.Rows, normalized)
		if key := rowKey(schema, visible, normalized, rowID); key != nil {
			result.Keys = append(result.Keys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return RowsResult{}, fmt.Errorf("读取行数据失败: %w", err)
	}

	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdent(table)).Scan(&result.Total); err != nil {
		return RowsResult{}, fmt.Errorf("统计行数失败: %w", err)
	}
	return result, nil
}

// InsertRow 新增一行。
func InsertRow(ctx context.Context, full, table string, values map[string]any) (int64, int64, error) {
	conn, err := openDBWritable(full)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, table)
	if err != nil {
		return 0, 0, err
	}
	if !schema.Writable {
		return 0, 0, fmt.Errorf("表 %s 不可写（视图或无可用主键）", table)
	}
	columns, args, err := insertColumns(schema, values)
	if err != nil {
		return 0, 0, err
	}
	statement := `INSERT INTO ` + quoteIdent(table)
	if len(columns) == 0 {
		statement += ` DEFAULT VALUES`
	} else {
		quoted := make([]string, 0, len(columns))
		holders := make([]string, 0, len(columns))
		for _, column := range columns {
			quoted = append(quoted, quoteIdent(column.Name))
			holders = append(holders, "?")
		}
		statement += ` (` + strings.Join(quoted, ", ") + `) VALUES (` + strings.Join(holders, ", ") + `)`
	}
	return execWrite(ctx, conn, statement, args)
}

// UpdateRow 按行定位键更新一行。
func UpdateRow(ctx context.Context, full, table string, keys, values map[string]any) (int64, error) {
	conn, err := openDBWritable(full)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, table)
	if err != nil {
		return 0, err
	}
	if !schema.Writable {
		return 0, fmt.Errorf("表 %s 不可写（视图或无可用主键）", table)
	}
	if len(values) == 0 {
		return 0, fmt.Errorf("没有需要更新的字段")
	}
	keyClause, keyArgs, err := buildKeyClause(schema, keys)
	if err != nil {
		return 0, err
	}
	setClause, setArgs, err := updateSetClause(schema, values)
	if err != nil {
		return 0, err
	}
	statement := `UPDATE ` + quoteIdent(table) + ` SET ` + setClause + ` WHERE ` + keyClause
	args := append(setArgs, keyArgs...)
	affected, _, err := execWrite(ctx, conn, statement, args)
	return affected, err
}

// DeleteRow 按行定位键删除一行。
func DeleteRow(ctx context.Context, full, table string, keys map[string]any) (int64, error) {
	conn, err := openDBWritable(full)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, table)
	if err != nil {
		return 0, err
	}
	if !schema.Writable {
		return 0, fmt.Errorf("表 %s 不可写（视图或无可用主键）", table)
	}
	keyClause, args, err := buildKeyClause(schema, keys)
	if err != nil {
		return 0, err
	}
	statement := `DELETE FROM ` + quoteIdent(table) + ` WHERE ` + keyClause
	affected, _, err := execWrite(ctx, conn, statement, args)
	return affected, err
}

// execWrite 在事务中执行一条写语句。
func execWrite(ctx context.Context, conn *sql.DB, statement string, args []any) (int64, int64, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("开启事务失败: %w", err)
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, fmt.Errorf("写入失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("提交事务失败: %w", err)
	}
	affected, _ := result.RowsAffected()
	lastID, _ := result.LastInsertId()
	return affected, lastID, nil
}

// visibleColumns 返回展示列（跳过虚拟表的隐藏列）。
func visibleColumns(schema TableSchema) []Column {
	out := make([]Column, 0, len(schema.Columns))
	for _, column := range schema.Columns {
		if column.Hidden {
			continue
		}
		out = append(out, column)
	}
	return out
}

// columnNames 提取列名。
func columnNames(columns []Column) []string {
	names := make([]string, 0, len(columns))
	for _, column := range columns {
		names = append(names, column.Name)
	}
	return names
}

// buildSelectSQL 构建 SELECT 列；隐式 rowid 作为额外定位列。
func buildSelectSQL(schema TableSchema, columns []Column) string {
	quoted := make([]string, 0, len(columns))
	for _, column := range columns {
		quoted = append(quoted, quoteIdent(column.Name))
	}
	if schema.RowIDKey {
		return `SELECT rowid, ` + strings.Join(quoted, ", ") + ` FROM ` + quoteIdent(schema.Table.Name)
	}
	return `SELECT ` + strings.Join(quoted, ", ") + ` FROM ` + quoteIdent(schema.Table.Name)
}

// buildOrderSQL 构建排序；默认按定位键排序，保证分页稳定。
func buildOrderSQL(schema TableSchema, sortColumn, order string) string {
	if sortColumn != "" {
		return ` ORDER BY ` + quoteIdent(sortColumn) + ` ` + strings.ToUpper(order)
	}
	if schema.RowIDKey {
		return ` ORDER BY rowid ASC`
	}
	if len(schema.KeyColumns) > 0 {
		quoted := make([]string, 0, len(schema.KeyColumns))
		for _, name := range schema.KeyColumns {
			quoted = append(quoted, quoteIdent(name))
		}
		return ` ORDER BY ` + strings.Join(quoted, ", ") + ` ASC`
	}
	return ""
}

// rowKey 构造行定位键。
func rowKey(schema TableSchema, columns []Column, values []any, rowID any) map[string]any {
	if schema.RowIDKey {
		return map[string]any{"rowid": normalizeDBValue(rowID)}
	}
	if len(schema.KeyColumns) == 0 {
		return nil
	}
	index := make(map[string]int, len(columns))
	for i, column := range columns {
		index[column.Name] = i
	}
	key := make(map[string]any, len(schema.KeyColumns))
	for _, name := range schema.KeyColumns {
		if i, ok := index[name]; ok && i < len(values) {
			key[name] = values[i]
		}
	}
	if len(key) != len(schema.KeyColumns) {
		return nil
	}
	return key
}

// insertColumns 校验新增值并生成列与参数。
func insertColumns(schema TableSchema, values map[string]any) ([]Column, []any, error) {
	byName := columnIndex(schema)
	for name := range values {
		column, ok := byName[name]
		if !ok {
			return nil, nil, fmt.Errorf("字段不存在: %s", name)
		}
		if column.Generated || column.Hidden {
			return nil, nil, fmt.Errorf("字段 %s 不可写", name)
		}
	}
	columns := make([]Column, 0, len(values))
	args := make([]any, 0, len(values))
	for _, column := range schema.Columns {
		if column.Hidden || column.Generated {
			continue
		}
		raw, ok := values[column.Name]
		if !ok {
			if column.NotNull && column.Default == "" && !autoIntegerKey(schema, column) {
				return nil, nil, fmt.Errorf("字段 %s 不能为空", column.Name)
			}
			continue
		}
		value, err := columnValue(column, raw)
		if err != nil {
			return nil, nil, err
		}
		columns = append(columns, column)
		args = append(args, value)
	}
	return columns, args, nil
}

// updateSetClause 校验更新值并生成 SET 子句。
func updateSetClause(schema TableSchema, values map[string]any) (string, []any, error) {
	byName := columnIndex(schema)
	keySet := make(map[string]bool, len(schema.KeyColumns))
	for _, name := range schema.KeyColumns {
		keySet[name] = true
	}
	names := make([]string, 0, len(values))
	for name, raw := range values {
		column, ok := byName[name]
		if !ok {
			return "", nil, fmt.Errorf("字段不存在: %s", name)
		}
		if keySet[name] {
			return "", nil, fmt.Errorf("主键字段 %s 不能通过行编辑修改", name)
		}
		if column.Generated || column.Hidden {
			return "", nil, fmt.Errorf("字段 %s 不可写", name)
		}
		if raw == nil && column.NotNull && column.Default == "" {
			return "", nil, fmt.Errorf("字段 %s 不能为空", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	args := make([]any, 0, len(names))
	for _, name := range names {
		column := byName[name]
		value, err := columnValue(column, values[name])
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, quoteIdent(name)+" = ?")
		args = append(args, value)
	}
	return strings.Join(parts, ", "), args, nil
}

// buildKeyClause 校验并生成 WHERE 定位条件。
func buildKeyClause(schema TableSchema, keys map[string]any) (string, []any, error) {
	if len(keys) == 0 {
		return "", nil, fmt.Errorf("缺少行定位键")
	}
	parts := make([]string, 0, len(schema.KeyColumns))
	args := make([]any, 0, len(schema.KeyColumns))
	if schema.RowIDKey {
		raw, ok := keys["rowid"]
		if !ok {
			return "", nil, fmt.Errorf("缺少 rowid")
		}
		value, err := rowidValue(raw)
		if err != nil {
			return "", nil, err
		}
		return "rowid = ?", []any{value}, nil
	}
	byName := columnIndex(schema)
	for _, name := range schema.KeyColumns {
		raw, ok := keys[name]
		if !ok {
			return "", nil, fmt.Errorf("缺少主键字段 %s", name)
		}
		column, ok := byName[name]
		if !ok {
			return "", nil, fmt.Errorf("主键字段不存在: %s", name)
		}
		value, err := columnValue(column, raw)
		if err != nil {
			return "", nil, err
		}
		if value == nil {
			parts = append(parts, quoteIdent(name)+" IS NULL")
			continue
		}
		parts = append(parts, quoteIdent(name)+" = ?")
		args = append(args, value)
	}
	if len(keys) != len(schema.KeyColumns) {
		return "", nil, fmt.Errorf("行定位键必须且只能包含主键字段")
	}
	return strings.Join(parts, " AND "), args, nil
}

// rowidValue 把前端 rowid 转为 int64。
func rowidValue(raw any) (int64, error) {
	switch value := raw.(type) {
	case int64:
		return value, nil
	case int:
		return int64(value), nil
	case float64:
		if value != float64(int64(value)) {
			return 0, fmt.Errorf("rowid 需要整数")
		}
		return int64(value), nil
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("rowid 需要整数: %s", value)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("rowid 需要整数")
	}
}

// columnIndex 建立列名到列的索引。
func columnIndex(schema TableSchema) map[string]Column {
	index := make(map[string]Column, len(schema.Columns))
	for _, column := range schema.Columns {
		index[column.Name] = column
	}
	return index
}

// autoIntegerKey 判断该列是否为可自动生成的单列 INTEGER 主键。
func autoIntegerKey(schema TableSchema, column Column) bool {
	return column.PK && len(schema.KeyColumns) == 1 &&
		schema.KeyColumns[0] == column.Name && columnAffinity(column.Type) == "integer"
}

// containsString 判断字符串是否在列表中。
func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
