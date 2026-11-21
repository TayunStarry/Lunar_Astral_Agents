package memory

import (
	"context"
	"strings"
)

// PrivateFactTexts 返回本地/私聊作用域里仍在生效的事实文本。
// 出口守卫用它做"私聊内容不能在群里复述"的影子检查：
// scope_id 为 local:* / private:* 的事实视为只在私域可见。
func (m *Memory) PrivateFactTexts(ctx context.Context, limit int) ([]string, error) {
	if m == nil || m.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT value_text FROM mem_facts
		WHERE valid_to IS NULL
		  AND (scope_id LIKE 'local:%' OR scope_id LIKE 'private:%')
		  AND LENGTH(TRIM(value_text)) >= 6
		ORDER BY last_seen_ts DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, limit)
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, text)
		}
	}
	return out, rows.Err()
}
