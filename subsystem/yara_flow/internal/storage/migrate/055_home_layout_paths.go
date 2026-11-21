package migrate

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
)

// 心灵办公：家目录从平铺改成 life/office 分区后，历史任务里的产物路径也要跟着改。
// 只改结构化路径字段，不动摘要/自由文本。
func init() {
	Register(Migration{
		Version:     55,
		Description: "家目录: 任务产物路径迁到 life/office",
		Up:          migrateTaskPaths,
	})
}

type taskPathRow struct {
	id         int64
	origin     string
	brief      string
	artifacts  string
	acceptance string
	verdict    string
}

func migrateTaskPaths(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, origin, brief, artifacts, acceptance, verdict FROM psyche_tasks`)
	if err != nil {
		return err
	}
	var list []taskPathRow
	for rows.Next() {
		var r taskPathRow
		if err := rows.Scan(&r.id, &r.origin, &r.brief, &r.artifacts, &r.acceptance, &r.verdict); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range list {
		brief := rewriteJSONPaths(r.brief, r.origin, map[string]bool{
			"project_dir": true, "deliverable": true, "outputs": true, "inputs": true,
		})
		artifacts := rewriteJSONPaths(r.artifacts, r.origin, nil)
		acceptance := rewriteJSONPaths(r.acceptance, r.origin, map[string]bool{
			"project": true, "deliverables": true, "inputs": true,
		})
		verdict := rewriteJSONPaths(r.verdict, r.origin, map[string]bool{
			"deliverable": true, "artifacts": true, "missing": true,
		})
		if brief == r.brief && artifacts == r.artifacts && acceptance == r.acceptance && verdict == r.verdict {
			continue
		}
		if _, err := tx.Exec(`UPDATE psyche_tasks SET brief=?, artifacts=?, acceptance=?, verdict=? WHERE id=?`,
			brief, artifacts, acceptance, verdict, r.id); err != nil {
			return err
		}
	}
	return nil
}

// rewriteJSONPaths 只重写指定字段（keys 为 nil 时按整个 JSON 数组处理）里的路径字符串。
func rewriteJSONPaths(raw, origin string, keys map[string]bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	changed := false
	switch t := v.(type) {
	case []any:
		for i, item := range t {
			if s, ok := item.(string); ok {
				ns := legacyTaskPath(s, origin)
				if ns != s {
					t[i] = ns
					changed = true
				}
			}
		}
	case map[string]any:
		for k, val := range t {
			if keys != nil && !keys[k] {
				continue
			}
			switch vv := val.(type) {
			case string:
				ns := legacyTaskPath(vv, origin)
				if ns != vv {
					t[k] = ns
					changed = true
				}
			case []any:
				for i, item := range vv {
					if s, ok := item.(string); ok {
						ns := legacyTaskPath(s, origin)
						if ns != s {
							vv[i] = ns
							changed = true
						}
					}
				}
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return string(out)
}

// legacyTaskPath 把旧路径换到 life/office；已经是新路径的不动。
func legacyTaskPath(p, origin string) string {
	p = filepath.ToSlash(strings.TrimSpace(p))
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, "life/") || strings.HasPrefix(p, "office/") {
		return p
	}
	if origin == "chat" {
		if p == "tasks" || strings.HasPrefix(p, "tasks/") || p == "tmp" || strings.HasPrefix(p, "tmp/") {
			return "office/" + p
		}
		return p
	}
	if p == "notes" || strings.HasPrefix(p, "notes/") ||
		p == "projects" || strings.HasPrefix(p, "projects/") ||
		p == "downloads" || strings.HasPrefix(p, "downloads/") {
		return "life/" + p
	}
	if p == "tmp" || strings.HasPrefix(p, "tmp/") {
		return "office/" + p
	}
	return p
}
