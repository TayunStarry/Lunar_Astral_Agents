package memory

import (
	"context"
	"encoding/json"
	"strings"
)

// factRow 是 mem_facts 的读侧投影，只取召回与展示需要的列。
type factRow struct {
	ID           int64
	PersonID     string
	ScopeID      string
	Key          string
	Value        string
	SubjectRole  string
	SpeakerID    string
	Confidence   float64
	ValidFrom    int64
	ValidTo      int64
	SourceMsgIDs []int64
	Embedding    []float32
}

// episodeRow 是 mem_episodes 的读侧投影。
type episodeRow struct {
	ID            int64
	ScopeID       string
	Topic         string
	Summary       string
	SubjectRole   string
	OwnerPersonID string
	Importance    float64
	EventTS       int64
	LastSeenTS    int64
	MsgIDs        []int64
	Embedding     []float32
}

// liveFacts 只读 live 事实（valid_to IS NULL）。没有 scope 就没有召回，绝不退化成全表查询。
func (m *Memory) liveFacts(ctx context.Context, scopeID string, personIDs []string, limit int) ([]factRow, error) {
	if scopeID == "" {
		return nil, ErrNoScope
	}
	q := `SELECT id,person_id,scope_id,fact_key,value_text,subject_role,speaker_id,confidence,valid_from,source_msg_ids
		FROM mem_facts WHERE valid_to IS NULL AND scope_id=?`
	args := []any{scopeID}
	if len(personIDs) > 0 {
		q += " AND person_id IN (" + placeholders(len(personIDs)) + ")"
		for _, p := range personIDs {
			args = append(args, p)
		}
	}
	q += " ORDER BY confidence DESC, valid_from DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []factRow
	for rows.Next() {
		var f factRow
		var ids string
		if err := rows.Scan(&f.ID, &f.PersonID, &f.ScopeID, &f.Key, &f.Value, &f.SubjectRole,
			&f.SpeakerID, &f.Confidence, &f.ValidFrom, &ids); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &f.SourceMsgIDs)
		out = append(out, f)
	}
	return out, rows.Err()
}

// episodes 读取 scope 内情景；ownerPersonID 非空时只返回该归属人的经历。
func (m *Memory) episodes(ctx context.Context, scopeID, ownerPersonID string, fromMS, toMS int64, limit int) ([]episodeRow, error) {
	if scopeID == "" {
		return nil, ErrNoScope
	}
	q := `SELECT id,scope_id,topic,summary,subject_role,owner_person_id,importance,event_ts,last_seen_ts,msg_ids
		FROM mem_episodes WHERE scope_id=? AND strength > 0`
	args := []any{scopeID}
	if strings.TrimSpace(ownerPersonID) != "" {
		q += " AND owner_person_id=?"
		args = append(args, ownerPersonID)
	}
	if fromMS > 0 {
		q += " AND event_ts>=?"
		args = append(args, fromMS)
	}
	if toMS > 0 {
		q += " AND event_ts<=?"
		args = append(args, toMS)
	}
	q += " ORDER BY importance DESC, last_seen_ts DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []episodeRow
	for rows.Next() {
		var e episodeRow
		var ids string
		if err := rows.Scan(&e.ID, &e.ScopeID, &e.Topic, &e.Summary, &e.SubjectRole,
			&e.OwnerPersonID, &e.Importance, &e.EventTS, &e.LastSeenTS, &ids); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &e.MsgIDs)
		out = append(out, e)
	}
	return out, rows.Err()
}

// factsByIDs 按向量索引命中的 id 回读事实行（含向量），并再次绑定 scope。
// 索引是进程内派生数据，可能与库里已关闭/删除的行短暂不一致，回读是唯一事实源。
func (m *Memory) factsByIDs(ctx context.Context, scopeID string, ids []int64) ([]factRow, error) {
	if scopeID == "" {
		return nil, ErrNoScope
	}
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, scopeID)
	for _, id := range ids {
		args = append(args, id)
	}
	q := `SELECT id,person_id,scope_id,fact_key,value_text,subject_role,speaker_id,confidence,valid_from,
			source_msg_ids,embedding
		FROM mem_facts WHERE valid_to IS NULL AND scope_id=? AND id IN (` + placeholders(len(ids)) + `)`
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []factRow
	for rows.Next() {
		var f factRow
		var idsJSON string
		var raw []byte
		if err := rows.Scan(&f.ID, &f.PersonID, &f.ScopeID, &f.Key, &f.Value, &f.SubjectRole,
			&f.SpeakerID, &f.Confidence, &f.ValidFrom, &idsJSON, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(idsJSON), &f.SourceMsgIDs)
		f.Embedding = decodeVector(raw, m.cfg.Embedding.Dim)
		out = append(out, f)
	}
	return out, rows.Err()
}

// episodesByIDs 按向量索引命中的 id 回读情景行（含向量），并再次绑定 scope。
func (m *Memory) episodesByIDs(ctx context.Context, scopeID string, ids []int64) ([]episodeRow, error) {
	if scopeID == "" {
		return nil, ErrNoScope
	}
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, scopeID)
	for _, id := range ids {
		args = append(args, id)
	}
	q := `SELECT id,scope_id,topic,summary,subject_role,owner_person_id,importance,event_ts,last_seen_ts,
			msg_ids,embedding
		FROM mem_episodes WHERE scope_id=? AND strength > 0 AND id IN (` + placeholders(len(ids)) + `)`
	rows, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []episodeRow
	for rows.Next() {
		var e episodeRow
		var idsJSON string
		var raw []byte
		if err := rows.Scan(&e.ID, &e.ScopeID, &e.Topic, &e.Summary, &e.SubjectRole,
			&e.OwnerPersonID, &e.Importance, &e.EventTS, &e.LastSeenTS, &idsJSON, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(idsJSON), &e.MsgIDs)
		e.Embedding = decodeVector(raw, m.cfg.Embedding.Dim)
		out = append(out, e)
	}
	return out, rows.Err()
}

// sourceScopeOK 读侧二次校验：来源消息必须属于同一 scope，防止跨群串入。
// 消息表不存在时（单元测试/裁剪库）视为通过，与写入闸门的口径一致。
func (m *Memory) sourceScopeOK(ctx context.Context, scopeID string, ids []int64) bool {
	if scopeID == "" || len(ids) == 0 {
		return false
	}
	kind, id, ok := strings.Cut(scopeID, ":")
	if !ok || id == "" || (kind != "group" && kind != "private") {
		return false
	}
	for _, msgID := range ids {
		var groupID string
		err := m.db.QueryRowContext(ctx, `SELECT group_id FROM messages WHERE id=?`, msgID).Scan(&groupID)
		if err != nil {
			if strings.Contains(err.Error(), "no such table") {
				return true
			}
			return false
		}
		if kind == "group" {
			if groupID != id {
				return false
			}
			continue
		}
		if groupID != "" && !strings.HasPrefix(groupID, "local:") {
			return false
		}
	}
	return true
}

// placeholders 生成 n 个 SQL 占位符。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("?")
	for i := 1; i < n; i++ {
		b.WriteString(",?")
	}
	return b.String()
}
