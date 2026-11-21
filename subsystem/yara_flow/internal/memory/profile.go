package memory

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ProfileCard 读取人物画像卡：优先 mem_profiles 投影，缺失时用该人的 live 事实即时拼装。
// 画像是按人纵向聚合，天然跨群，因此不绑定 scope。
func (m *Memory) ProfileCard(ctx context.Context, personID string, limit int) (string, error) {
	personID = strings.TrimSpace(personID)
	if personID == "" {
		return "", nil
	}

	var text string
	var manual int
	err := m.db.QueryRowContext(ctx,
		`SELECT text, manual_edited FROM mem_profiles WHERE person_id=?`, personID).Scan(&text, &manual)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	// 只有人工编辑过的画像才当权威；其余画像都是事实的视图，读时即时生成。
	if manual != 0 && strings.TrimSpace(text) != "" {
		return text, nil
	}

	if limit <= 0 {
		limit = 60
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, scope_id, fact_key, value_text, value_note, status, cardinality FROM mem_facts
		WHERE person_id=? AND status IN ('active','conflicted')
		ORDER BY CASE status WHEN 'active' THEN 0 ELSE 1 END,
		         confidence DESC, valid_from DESC, id DESC LIMIT ?`, personID, limit)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var facts []profileFact
	for rows.Next() {
		var f profileFact
		if err := rows.Scan(&f.ID, &f.ScopeID, &f.Key, &f.Value, &f.Note, &f.Status, &f.Cardinality); err != nil {
			return "", err
		}
		facts = append(facts, f)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	text, _ = renderProfileFacts(facts)
	return text, nil
}

// ResolvePersonID 把昵称解析成 person_id：先精确匹配 mem_members.display_name，再模糊匹配。
// 查不到返回空串，由调用方决定是否把原始输入直接当作 person_id。
func (m *Memory) ResolvePersonID(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}

	var personID string
	err := m.db.QueryRowContext(ctx, `
		SELECT person_id FROM mem_members WHERE display_name=?
		ORDER BY updated_at DESC LIMIT 1`, name).Scan(&personID)
	if err == nil {
		return personID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	err = m.db.QueryRowContext(ctx, `
		SELECT person_id FROM mem_members WHERE display_name LIKE ?
		ORDER BY updated_at DESC LIMIT 1`, "%"+name+"%").Scan(&personID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return personID, nil
}

// DisplayNames 批量取 person_id → 昵称，用于把召回结果渲染成人能读的名字。
// 同一人在多个群可能有不同昵称，展示用途取其一即可，不影响检索。
func (m *Memory) DisplayNames(ctx context.Context, personIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(personIDs))
	if len(personIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(personIDs))
	for _, id := range personIDs {
		args = append(args, id)
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT person_id, display_name FROM mem_members
		WHERE person_id IN (`+placeholders(len(personIDs))+`)
		ORDER BY updated_at DESC, display_name ASC`, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return out, nil
		}
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		// 同一人在多个群可能有不同昵称，取最近更新的那个。
		if _, ok := out[id]; !ok {
			out[id] = name
		}
	}
	return out, rows.Err()
}
