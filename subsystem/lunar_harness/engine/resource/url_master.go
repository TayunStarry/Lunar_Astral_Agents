package resource

// url_master.go 统一 URL 主表的读写：URL ⇄ 解析文本唯一绑定
//
// 约定：
//   - 本地资源的目标 URL 是服务相对路由 /file/read/<rel>（不带主机与端口）；
//   - 外部链接按 url_norm.go 的规则规范化，同一内容只留一行；
//   - 描述（parse_text / parse_state / parse_source / parsed_at）是这条 URL 的唯一解读结果，
//     写入只经 description.go 的 SetDescription，读取统一经 DescriptionOf；
//   - bound_handle 记录占用该 URL 的句柄，偏唯一索引保证全局一对一。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// urlMasterColumns url_master 的扫描列（与 scanURLRecord 严格对齐）
const urlMasterColumns = `id, url, parse_text, parse_state, parse_source, bound_handle, kind, name, ext, mime,
	content_hash, blob_path, size_bytes, width, height, duration_ms, title, tags, origin, retain,
	state, section_count, created_at, used_at, parsed_at, blob_owned`

// scanURLRecord 按 urlMasterColumns 顺序扫描一行
func scanURLRecord(scanner interface{ Scan(...any) error }) (Resource, error) {
	var res Resource
	var tagsJSON, bound string
	var blobOwned int
	var parsedAt int64
	err := scanner.Scan(&res.ID, &res.URL, &res.ParseText, &res.ParseState, &res.ParseSource, &bound, &res.Kind,
		&res.Name, &res.Ext, &res.MIME, &res.ContentHash, &res.BlobPath, &res.SizeBytes,
		&res.Width, &res.Height, &res.DurationMS, &res.Title, &tagsJSON, &res.Origin, &res.Retain,
		&res.State, &res.SectionCount, &res.CreatedAt, &res.UsedAt, &parsedAt, &blobOwned)
	if err != nil {
		return res, err
	}
	res.BlobOwned = blobOwned != 0
	res.ParsedAt = parsedAt
	res.Tags = []string{}
	if tagsJSON != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &res.Tags)
	}
	if bound != "" {
		if handle, ok := ParseHandle(bound); ok {
			res.Handle = FormatHandle(handle.Kind, handle.Seq)
			res.Kind = handle.Kind
			res.Seq = handle.Seq
		}
	}
	// API 兼容：Summary 只暴露有效期内的统一描述，避免 UI 展示已过期/失败文本。
	res.Summary = DescriptionOf(res)
	return res, nil
}

// findURLRecord 按规范化 URL 查主表记录
func (d *store) findURLRecord(raw string) (Resource, bool) {
	norm := NormalizeURL(raw)
	if norm == "" {
		return Resource{}, false
	}
	row := d.db.QueryRow(`SELECT `+urlMasterColumns+` FROM url_master WHERE url = ?`, norm)
	res, err := scanURLRecord(row)
	if err != nil {
		return Resource{}, false
	}
	return res, true
}

// upsertURLRecord 写入或用元数据刷新 URL 记录（不含句柄绑定）
//
// 既有记录保留原描述、状态与来源；描述变更只经 SetDescription 显式写入。
func (d *store) upsertURLRecord(res *Resource) error {
	now := time.Now().Unix()
	if res.ParseState == "" {
		res.ParseState = ParseNone
	}
	if res.State == "" {
		res.State = StateActive
	}
	if res.Retain == "" {
		res.Retain = DefaultRetain(res.Origin)
	}
	if res.CreatedAt == 0 {
		res.CreatedAt = now
	}
	if res.UsedAt == 0 {
		res.UsedAt = res.CreatedAt
	}
	existing, found := d.findURLRecord(res.URL)
	if !found {
		tagsJSON := tagsToJSON(res.Tags)
		// parsed_at 只表示「解析文本实际写入时间」：没有文本时保持 0
		parsedAt := int64(0)
		if strings.TrimSpace(res.ParseText) != "" {
			parsedAt = now
		}
		result, err := d.db.Exec(`INSERT INTO url_master
			(url, parse_text, parse_state, parse_source, kind, name, ext, mime, content_hash, blob_path, size_bytes,
			 width, height, duration_ms, title, tags, origin, retain, state, section_count,
			 created_at, used_at, parsed_at, blob_owned)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			res.URL, res.ParseText, res.ParseState, res.ParseSource, res.Kind, res.Name, res.Ext, res.MIME,
			res.ContentHash, res.BlobPath, res.SizeBytes, res.Width, res.Height, res.DurationMS,
			res.Title, tagsJSON, res.Origin, res.Retain, res.State, res.SectionCount,
			res.CreatedAt, res.UsedAt, parsedAt, boolToInt(res.BlobOwned))
		if err != nil {
			return err
		}
		res.ID, _ = result.LastInsertId()
		return nil
	}
	// 既有记录：复用 ID，刷新可变的元数据；已有描述及其来源原样保留
	res.ID = existing.ID
	res.ParseText = existing.ParseText
	res.ParseState = existing.ParseState
	res.ParseSource = existing.ParseSource
	if res.ParseState == ParseNone && strings.TrimSpace(res.ParseText) != "" {
		res.ParseState = ParseReady
	}
	// 已绑定句柄时类型由句柄表决定，主表不再改写 kind，避免检索缓存污染视频句柄
	kind := res.Kind
	if existing.Handle != "" {
		kind = existing.Kind
	}
	tagsJSON := tagsToJSON(res.Tags)
	_, err := d.db.Exec(`UPDATE url_master SET kind = ?, name = ?, ext = ?, mime = ?, content_hash = ?,
		blob_path = ?, size_bytes = ?, width = ?, height = ?, duration_ms = ?, title = ?, tags = ?,
		origin = ?, retain = ?, state = ?, section_count = ?, used_at = ? WHERE id = ?`,
		kind, res.Name, res.Ext, res.MIME, res.ContentHash, res.BlobPath, res.SizeBytes,
		res.Width, res.Height, res.DurationMS, res.Title, tagsJSON, res.Origin, res.Retain,
		res.State, res.SectionCount, now, existing.ID)
	if err != nil {
		return err
	}
	bound, _ := d.findURLRecord(res.URL)
	res.Handle, res.Seq = bound.Handle, bound.Seq
	return nil
}

// UpdateResourceDescription 按资源 ID 写入描述（唯一 SQL 写入口）
//
// 只有非空文本才会写入；文本变化或状态从非 ready 恢复时更新 parsed_at。
func (d *store) UpdateResourceDescription(id int64, text, source string) error {
	now := time.Now().Unix()
	result, err := d.db.Exec(`UPDATE url_master SET parse_text = ?, parse_state = ?, parse_source = ?,
		parsed_at = CASE WHEN parse_text <> ? OR parse_state <> ? THEN ? ELSE parsed_at END,
		used_at = ? WHERE id = ?`,
		text, ParseReady, source, text, ParseReady, now, now, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("资源不存在: %d", id)
	}
	return nil
}

// MarkResourceDescriptionFailed 标记资源描述失败（保留已有文本但令其不再命中）
func (d *store) MarkResourceDescriptionFailed(id int64) error {
	result, err := d.db.Exec(`UPDATE url_master SET parse_state = ? WHERE id = ?`, ParseFailed, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("资源不存在: %d", id)
	}
	return nil
}

// tagsToJSON 序列化标签（nil 视为空数组）
func tagsToJSON(tags []string) string {
	raw, err := json.Marshal(tags)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// boolToInt SQLite 没有布尔类型，统一以 0/1 存取
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// rollbackTx 回滚事务（忽略错误）
func rollbackTx(tx *sql.Tx) {
	if tx != nil {
		_ = tx.Rollback()
	}
}
