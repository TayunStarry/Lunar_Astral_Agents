package dbadmin

// query.go SQL 控制台：语句分类与执行。
//
// 放行单条 SELECT / EXPLAIN / PRAGMA 查询，以及单条 INSERT / UPDATE / DELETE / REPLACE。
// 禁止 DDL、事务控制与多语句；UPDATE / DELETE 必须带 WHERE，避免误改整表。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// ExecuteQuery 执行一条 SQL 并返回结果。
func ExecuteQuery(ctx context.Context, full, statement string) (QueryResult, error) {
	statement = strings.TrimSpace(statement)
	kind, err := classifySQL(statement)
	if err != nil {
		return QueryResult{}, err
	}
	start := time.Now()
	if kind == queryKindRead {
		conn, err := openDBReadOnly(full)
		if err != nil {
			return QueryResult{}, err
		}
		defer conn.Close()
		result, err := runReadQuery(ctx, conn, statement)
		result.Kind = queryKindRead
		result.ElapsedMS = time.Since(start).Milliseconds()
		return result, err
	}

	conn, err := openDBWritable(full)
	if err != nil {
		return QueryResult{}, err
	}
	defer conn.Close()
	affected, lastID, err := execWrite(ctx, conn, statement, nil)
	if err != nil {
		return QueryResult{}, err
	}
	return QueryResult{
		Kind:         queryKindWrite,
		Affected:     affected,
		LastInsertID: lastID,
		ElapsedMS:    time.Since(start).Milliseconds(),
	}, nil
}

// runReadQuery 执行只读语句并读取结果，超过行数上限时截断。
func runReadQuery(ctx context.Context, conn *sql.DB, statement string) (QueryResult, error) {
	rows, err := conn.QueryContext(ctx, statement)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return QueryResult{}, fmt.Errorf("查询超时（%s），请缩小查询范围", queryTimeout)
		}
		return QueryResult{}, fmt.Errorf("查询失败: %w", err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return QueryResult{}, fmt.Errorf("读取结果列失败: %w", err)
	}
	result := QueryResult{Columns: columns, Rows: make([][]any, 0, 32)}
	for rows.Next() {
		if len(result.Rows) >= maxQueryRows {
			result.Truncated = true
			break
		}
		holders := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range holders {
			pointers[i] = &holders[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return QueryResult{}, fmt.Errorf("读取结果失败: %w", err)
		}
		row := make([]any, len(columns))
		for i, value := range holders {
			row[i] = normalizeDBValue(value)
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return QueryResult{}, fmt.Errorf("查询超时（%s），请缩小查询范围", queryTimeout)
		}
		return QueryResult{}, fmt.Errorf("读取结果失败: %w", err)
	}
	result.RowCount = len(result.Rows)
	return result, nil
}

// classifySQL 判断语句类型并做安全校验。
func classifySQL(text string) (string, error) {
	code, count := stripSQLNoise(text)
	if count == 0 {
		return "", fmt.Errorf("SQL 不能为空")
	}
	if count > 1 {
		return "", fmt.Errorf("一次只能执行一条语句（检测到多条以分号分隔的语句）")
	}
	words := sqlWords(code)
	if len(words) == 0 {
		return "", fmt.Errorf("SQL 不能为空")
	}
	first := words[0]
	switch first {
	case "SELECT", "EXPLAIN":
		if word := findWordIn(words[1:], writeSQLWords); word != "" {
			return "", fmt.Errorf("只读语句中不能包含写操作（%s）", word)
		}
		return queryKindRead, nil
	case "PRAGMA":
		if strings.Contains(code, "=") {
			return "", fmt.Errorf("不允许通过 PRAGMA 修改数据库设置")
		}
		return queryKindRead, nil
	case "WITH":
		return "", fmt.Errorf("暂不支持 WITH 公共表表达式，请改写为直接 SELECT / INSERT / UPDATE / DELETE")
	}
	if !writeSQLWords[first] {
		if ddlSQLWords[first] {
			return "", fmt.Errorf("不允许结构变更或事务控制语句（%s）", first)
		}
		return "", fmt.Errorf("只支持 SELECT / EXPLAIN / PRAGMA 查询，或 INSERT / UPDATE / DELETE / REPLACE")
	}
	if word := findWordIn(words[1:], ddlSQLWords); word != "" {
		return "", fmt.Errorf("行级写语句中不能包含结构变更或事务控制关键字（%s）", word)
	}
	if (first == "UPDATE" || first == "DELETE") && !hasWord(words[1:], "WHERE") {
		return "", fmt.Errorf("%s 必须带 WHERE 条件，避免修改整张表", first)
	}
	return queryKindWrite, nil
}

// stripSQLNoise 剥离字符串、标识符与注释，返回可分类的代码文本与语句数量。
func stripSQLNoise(text string) (string, int) {
	runes := []rune(text)
	var out strings.Builder
	statements := 0
	hasContent := false
	for i := 0; i < len(runes); i++ {
		switch c := runes[i]; {
		case c == '\'' || c == '"' || c == '`':
			hasContent = true
			out.WriteByte(' ')
			for i++; i < len(runes); i++ {
				if runes[i] != c {
					continue
				}
				if i+1 < len(runes) && runes[i+1] == c {
					i++
					continue
				}
				break
			}
		case c == '[':
			hasContent = true
			out.WriteByte(' ')
			for i++; i < len(runes) && runes[i] != ']'; i++ {
			}
		case c == '-' && i+1 < len(runes) && runes[i+1] == '-':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			out.WriteByte(' ')
		case c == '/' && i+1 < len(runes) && runes[i+1] == '*':
			i += 2
			for i+1 < len(runes) && !(runes[i] == '*' && runes[i+1] == '/') {
				i++
			}
			i++
			out.WriteByte(' ')
		case c == ';':
			if hasContent {
				statements++
				hasContent = false
			}
			out.WriteByte(' ')
		default:
			if !unicode.IsSpace(c) {
				hasContent = true
			}
			out.WriteRune(c)
		}
	}
	if hasContent {
		statements++
	}
	return out.String(), statements
}

// sqlWords 提取关键字候选（字母 / 数字 / 下划线），统一大写。
func sqlWords(code string) []string {
	words := make([]string, 0, 16)
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			words = append(words, strings.ToUpper(current.String()))
			current.Reset()
		}
	}
	for _, c := range code {
		if c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c) {
			current.WriteRune(c)
			continue
		}
		flush()
	}
	flush()
	return words
}

// findWordIn 返回列表中命中的关键字。
func findWordIn(words []string, set map[string]bool) string {
	for _, word := range words {
		if set[word] {
			return word
		}
	}
	return ""
}

// hasWord 判断关键字是否出现。
func hasWord(words []string, target string) bool {
	for _, word := range words {
		if word == target {
			return true
		}
	}
	return false
}
