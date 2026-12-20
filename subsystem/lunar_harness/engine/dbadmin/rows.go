package dbadmin

// rows.go 行数据读取与行级增删改。
//
// 更新 / 删除必须携带完整行定位键：显式主键列，或没有主键时的 rowid。
// 视图与 WITHOUT ROWID 且无主键的表只允许读取。

import (
	"fmt"
	"database/sql"
	"strings"
	"context"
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

