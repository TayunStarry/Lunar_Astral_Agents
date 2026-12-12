package kvcache

// catalog.go 目录库的读写：模型水位、事件流水、策略快照。
//
// 所有 SQL 只出现在本文件与 schema.go：上层（Manager / 控制台 / 端点）只认
// 结构体，不拼 SQL —— 将来把目录换成别的存储也只是替换这两个文件。

import (
	"database/sql"
	"time"
)

// ModelRow 一个模型指纹的常驻水位。
type ModelRow struct {
	Owner       string
	Entries     int   // 内存层份数
	Bytes       int64 // 内存层字节
	DiskEntries int   // SSD 层份数
	DiskBytes   int64 // SSD 层块字节（去重后）
	Present     bool
	UpdatedAt   time.Time
}

// EventRow 一条 KV 事件流水。
type EventRow struct {
	At    time.Time
	Kind  string
	Count int64
	MB    float64
}

// modelWatermark 原生侧上报的一行水位（来自 ht_kv_inventory 的 models 数组）。
type modelWatermark struct {
	Owner       string `json:"owner"`
	Entries     int    `json:"entries"`
	Bytes       int64  `json:"bytes"`
	DiskEntries int    `json:"disk_entries"`
	DiskBytes   int64  `json:"disk_bytes"`
}

// upsertModels 用一次对账结果覆盖 kv_model：出现的更新水位并标驻留，
// 库里有、本次没出现的标为已消失（entries/bytes 归零，行保留）。
func upsertModels(db *sql.DB, rows []modelWatermark, now time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	seen := make(map[string]struct{}, len(rows))
	ts := now.Unix()
	for _, row := range rows {
		seen[row.Owner] = struct{}{}
		if _, err := tx.Exec(
			`INSERT INTO kv_model(owner, entries, bytes, disk_entries, disk_bytes, present, updated_at)
			 VALUES (?, ?, ?, ?, ?, 1, ?)
			 ON CONFLICT(owner) DO UPDATE SET
			   entries = excluded.entries,
			   bytes = excluded.bytes,
			   disk_entries = excluded.disk_entries,
			   disk_bytes = excluded.disk_bytes,
			   present = 1,
			   updated_at = excluded.updated_at`,
			row.Owner, row.Entries, row.Bytes, row.DiskEntries, row.DiskBytes, ts,
		); err != nil {
			return err
		}
	}
	stale, err := tx.Query(`SELECT owner FROM kv_model WHERE present = 1`)
	if err != nil {
		return err
	}
	var gone []string
	for stale.Next() {
		var owner string
		if err := stale.Scan(&owner); err != nil {
			stale.Close()
			return err
		}
		if _, ok := seen[owner]; !ok {
			gone = append(gone, owner)
		}
	}
	if err := stale.Err(); err != nil {
		stale.Close()
		return err
	}
	stale.Close()
	for _, owner := range gone {
		if _, err := tx.Exec(
			`UPDATE kv_model SET entries = 0, bytes = 0, disk_entries = 0, disk_bytes = 0,
			                    present = 0, updated_at = ? WHERE owner = ?`,
			ts, owner,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// appendEvents 追加一批事件（只记非零增量）。
func appendEvents(db *sql.DB, events []EventRow) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range events {
		if _, err := tx.Exec(
			`INSERT INTO kv_event(at, kind, count, mb) VALUES (?, ?, ?, ?)`,
			e.At.Unix(), e.Kind, e.Count, e.MB,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// loadModels 读取全部已知模型水位，按 owner 排序（同一份输入同一份输出）。
func loadModels(db *sql.DB) ([]ModelRow, error) {
	rows, err := db.Query(
		`SELECT owner, entries, bytes, disk_entries, disk_bytes, present, updated_at
		 FROM kv_model ORDER BY owner`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelRow
	for rows.Next() {
		var row ModelRow
		var present int
		var updated int64
		if err := rows.Scan(&row.Owner, &row.Entries, &row.Bytes, &row.DiskEntries, &row.DiskBytes,
			&present, &updated); err != nil {
			return nil, err
		}
		row.Present = present == 1
		row.UpdatedAt = time.Unix(updated, 0)
		out = append(out, row)
	}
	return out, rows.Err()
}

// recentEvents 读取最近 limit 条事件（新在前）。
func recentEvents(db *sql.DB, limit int) ([]EventRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.Query(`SELECT at, kind, count, mb FROM kv_event ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventRow
	for rows.Next() {
		var e EventRow
		var at int64
		if err := rows.Scan(&at, &e.Kind, &e.Count, &e.MB); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// savePolicy 记录最近一次成功下发的策略，便于重启后对比「配置 → 实际生效」。
func savePolicy(db *sql.DB, policyJSON string, now time.Time) error {
	_, err := db.Exec(
		`INSERT INTO meta(key, value) VALUES ('policy_json', ?), ('policy_at', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		policyJSON, now.Unix(),
	)
	return err
}
