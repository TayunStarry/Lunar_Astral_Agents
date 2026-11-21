package dbadmin

// db.go 数据库打开、表结构读取与单元格值规整。

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"LunarSubsystem/LunarHarness/engine/dbopen"
)

// openDBReadOnly 以只读方式打开数据库。
func openDBReadOnly(full string) (*sql.DB, error) {
	conn, err := dbopen.Open(full, dbopen.Options{ReadOnly: true, MaxOpenConns: 1})
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	return conn, nil
}

// openDBWritable 以可写方式打开数据库；单连接避免并发写互相锁住。
func openDBWritable(full string) (*sql.DB, error) {
	conn, err := dbopen.Open(full, dbopen.Options{MaxOpenConns: 1, ForeignKeys: true})
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	return conn, nil
}

// countTablesAndViews 统计库内用户表与视图数量。
func countTablesAndViews(full string) (tables, views int, err error) {
	conn, err := openDBReadOnly(full)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	rows, err := conn.Query(`SELECT type, COUNT(*) FROM sqlite_master
		WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%'
		GROUP BY type`)
	if err != nil {
		return 0, 0, fmt.Errorf("读取表数量失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			return 0, 0, fmt.Errorf("读取表数量失败: %w", err)
		}
		if kind == "view" {
			views = count
		} else {
			tables = count
		}
	}
	return tables, views, rows.Err()
}

// readTables 返回用户表与视图（排除 sqlite_ 内部表）。
func readTables(conn *sql.DB) ([]Table, error) {
	rows, err := conn.Query(`SELECT name, type FROM sqlite_master
		WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%'
		ORDER BY type, name`)
	if err != nil {
		return nil, fmt.Errorf("读取表清单失败: %w", err)
	}
	defer rows.Close()
	tables := make([]Table, 0, 16)
	for rows.Next() {
		var item Table
		if err := rows.Scan(&item.Name, &item.Type); err != nil {
			return nil, fmt.Errorf("读取表清单失败: %w", err)
		}
		tables = append(tables, item)
	}
	return tables, rows.Err()
}

// readTableKind 校验表名并返回 table / view。
func readTableKind(conn *sql.DB, table string) (string, error) {
	var kind string
	err := conn.QueryRow(`SELECT type FROM sqlite_master
		WHERE name = ? AND type IN ('table', 'view')`, table).Scan(&kind)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("表不存在: %s", table)
	}
	if err != nil {
		return "", fmt.Errorf("读取表信息失败: %w", err)
	}
	return kind, nil
}

// loadTableSchema 读取单表结构、主键信息与可写状态。
func loadTableSchema(conn *sql.DB, table string) (TableSchema, error) {
	kind, err := readTableKind(conn, table)
	if err != nil {
		return TableSchema{}, err
	}
	schema := TableSchema{Table: Table{Name: table, Type: kind}}
	columns, err := readTableColumns(conn, table)
	if err != nil {
		return TableSchema{}, err
	}
	schema.Columns = columns

	withoutRowID := false
	if kind == "table" {
		var statement sql.NullString
		_ = conn.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ? AND type = 'table'`, table).Scan(&statement)
		withoutRowID = strings.Contains(strings.ToUpper(statement.String), "WITHOUT ROWID")
	}
	schema.WithoutRowID = withoutRowID

	keys := make([]Column, 0, 2)
	for _, column := range columns {
		if column.PK {
			keys = append(keys, column)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].PKOrder < keys[j].PKOrder })
	if len(keys) > 0 {
		for _, column := range keys {
			schema.KeyColumns = append(schema.KeyColumns, column.Name)
		}
	} else if kind == "table" && !withoutRowID {
		schema.KeyColumns = []string{"rowid"}
		schema.RowIDKey = true
	}
	schema.Writable = kind == "table" && len(schema.KeyColumns) > 0 &&
		!strings.HasPrefix(strings.ToLower(table), "sqlite_")
	return schema, nil
}

// readTableColumns 通过 PRAGMA table_xinfo 读取列名、类型、非空、主键、默认值与生成列标记。
func readTableColumns(conn *sql.DB, table string) ([]Column, error) {
	rows, err := conn.Query(`PRAGMA table_xinfo(` + quoteIdent(table) + `)`)
	if err != nil {
		return nil, fmt.Errorf("读取表结构失败: %w", err)
	}
	defer rows.Close()
	columns := make([]Column, 0, 16)
	for rows.Next() {
		var (
			cid       int
			name      string
			columnTyp string
			notNull   int
			defaultV  sql.NullString
			primary   int
			hidden    int
		)
		if err := rows.Scan(&cid, &name, &columnTyp, &notNull, &defaultV, &primary, &hidden); err != nil {
			return nil, fmt.Errorf("读取表结构失败: %w", err)
		}
		columns = append(columns, Column{
			Name:      name,
			Type:      columnTyp,
			NotNull:   notNull != 0,
			PK:        primary > 0,
			PKOrder:   primary,
			Default:   defaultV.String,
			Generated: hidden >= 2,
			Hidden:    hidden == 1,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取表结构失败: %w", err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("表结构为空: %s", table)
	}
	return columns, nil
}

// readAllSchemas 读取库内全部表与视图的结构。
func readAllSchemas(conn *sql.DB) ([]TableSchema, error) {
	tables, err := readTables(conn)
	if err != nil {
		return nil, err
	}
	schemas := make([]TableSchema, 0, len(tables))
	for _, table := range tables {
		schema, err := loadTableSchema(conn, table.Name)
		if err != nil {
			continue
		}
		schemas = append(schemas, schema)
	}
	return schemas, nil
}

// quoteIdent 双引号包裹标识符，内部双引号按 SQL 规则转义。
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// normalizeDBValue 把驱动返回值转为可 JSON 化的标量。
func normalizeDBValue(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case []byte:
		if utf8.Valid(typed) {
			if len(typed) > maxCellBytes {
				return string(typed[:maxCellBytes]) + "…"
			}
			return string(typed)
		}
		if len(typed) > maxCellBytes {
			return "0x" + hex.EncodeToString(typed[:maxCellBytes]) + "…"
		}
		return "0x" + hex.EncodeToString(typed)
	case time.Time:
		return typed.Format("2006-01-02 15:04:05")
	default:
		return typed
	}
}

// columnValue 按列类型把前端值转换为驱动可接受的值。
func columnValue(column Column, raw any) (any, error) {
	if column.Generated || column.Hidden {
		return nil, fmt.Errorf("字段 %s 不可写", column.Name)
	}
	if raw == nil {
		if column.NotNull && column.Default == "" && !column.PK {
			return nil, fmt.Errorf("字段 %s 不能为空", column.Name)
		}
		return nil, nil
	}
	affinity := columnAffinity(column.Type)
	switch affinity {
	case "integer":
		return integerValue(column, raw)
	case "real":
		return realValue(column, raw)
	case "blob":
		if text, ok := raw.(string); ok {
			return []byte(text), nil
		}
		return []byte(fmt.Sprint(raw)), nil
	case "numeric":
		return columnValueForNumeric(column, raw)
	default:
		if text, ok := raw.(string); ok {
			return text, nil
		}
		return fmt.Sprint(raw), nil
	}
}

// integerValue 把前端值转为 int64。
func integerValue(column Column, raw any) (any, error) {
	switch value := raw.(type) {
	case int64:
		return value, nil
	case int:
		return int64(value), nil
	case float64:
		if math.Trunc(value) != value {
			return nil, fmt.Errorf("字段 %s 需要整数", column.Name)
		}
		return int64(value), nil
	case bool:
		if value {
			return int64(1), nil
		}
		return int64(0), nil
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			if column.NotNull {
				return nil, fmt.Errorf("字段 %s 不能为空", column.Name)
			}
			return nil, nil
		}
		parsed, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("字段 %s 需要整数: %s", column.Name, text)
		}
		return parsed, nil
	default:
		return nil, fmt.Errorf("字段 %s 需要整数", column.Name)
	}
}

// realValue 把前端值转为 float64。
func realValue(column Column, raw any) (any, error) {
	switch value := raw.(type) {
	case float64:
		return value, nil
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			if column.NotNull {
				return nil, fmt.Errorf("字段 %s 不能为空", column.Name)
			}
			return nil, nil
		}
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("字段 %s 需要数字: %s", column.Name, text)
		}
		return parsed, nil
	default:
		return nil, fmt.Errorf("字段 %s 需要数字", column.Name)
	}
}

// columnAffinity 按 SQLite 类型亲和性分类。
func columnAffinity(declType string) string {
	upper := strings.ToUpper(declType)
	switch {
	case strings.Contains(upper, "INT"):
		return "integer"
	case strings.Contains(upper, "CHAR"), strings.Contains(upper, "CLOB"), strings.Contains(upper, "TEXT"):
		return "text"
	case strings.Contains(upper, "BLOB"), upper == "":
		return "text"
	case strings.Contains(upper, "REAL"), strings.Contains(upper, "FLOA"), strings.Contains(upper, "DOUB"):
		return "real"
	default:
		return "numeric"
	}
}

// columnValueForAffinity 处理 NUMERIC 亲和性：整数优先，失败再按浮点，最后保留文本。
func columnValueForNumeric(column Column, raw any) (any, error) {
	if text, ok := raw.(string); ok {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			if column.NotNull {
				return nil, fmt.Errorf("字段 %s 不能为空", column.Name)
			}
			return nil, nil
		}
		if parsed, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return parsed, nil
		}
		if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return parsed, nil
		}
		return nil, fmt.Errorf("字段 %s 需要数字: %s", column.Name, text)
	}
	return raw, nil
}
