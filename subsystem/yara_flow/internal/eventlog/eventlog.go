// Package eventlog 是进程内唯一的事件日志：只追加、按序读。
//
// 它不解释事件，也不决定"该不该做"；只回答"发生过什么"。
// 当前处于影子阶段：时钟的 business tick 先写进来，生产读路径仍走旧代码。
//
// 设计约束见 docs/specs/unified-architecture/TARGET.md §1（真相）与 §3.4（tick 是事件）。
package eventlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Event 一条已发生的事实。
type Event struct {
	// Seq 全局单调递增，由存储分配。
	Seq int64
	// SessionID 这条事实属于哪个会话/作用域（如 "psyche"、"group:123456"）。
	SessionID string
	// Type 事件类型（如 "tick"、"inbound_msg"、"outbound_msg"）。
	Type string
	// Payload 事件自己的字段，保持原始 JSON，不在这里解析。
	Payload   json.RawMessage
	CreatedAt time.Time
}

// Log 是事件日志的读写接口。
//
// Append 必须快速返回：它会被时钟的派发 goroutine 直接调用。
type Log interface {
	Append(ctx context.Context, e Event) (int64, error)
	Since(ctx context.Context, sessionID string, seq int64, limit int) ([]Event, error)
	// Tail 读取某会话最近的 limit 条事件，仍按 seq 升序返回。
	// 排障/对账看的是"刚刚发生了什么"，用 Since(0) 只能拿到最早的一段。
	Tail(ctx context.Context, sessionID string, limit int) ([]Event, error)
	// Sessions 列出最近有事件的会话，按最后写入时间倒序。
	Sessions(ctx context.Context, limit int) ([]SessionSummary, error)
}

// SessionSummary 会话列表项，供 /debug/sessions 使用。
type SessionSummary struct {
	SessionID string    `json:"session_id"`
	Events    int       `json:"events"`
	LastAt    time.Time `json:"last_at"`
}

// Nop 丢弃所有事件，用于没有数据库的测试/降级路径。
func Nop() Log { return nopLog{} }

var (
	defaultMu  sync.RWMutex
	defaultLog Log = nopLog{}
)

// SetDefault 注册进程默认事件日志（启动时由 main 注入）。
func SetDefault(l Log) {
	if l == nil {
		l = nopLog{}
	}
	defaultMu.Lock()
	defaultLog = l
	defaultMu.Unlock()
}

// Default 返回进程默认事件日志；未注入时是 Nop，调用方不必判空。
func Default() Log {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultLog
}

type nopLog struct{}

func (nopLog) Append(context.Context, Event) (int64, error) { return 0, nil }
func (nopLog) Since(context.Context, string, int64, int) ([]Event, error) {
	return nil, nil
}
func (nopLog) Tail(context.Context, string, int) ([]Event, error) { return nil, nil }
func (nopLog) Sessions(context.Context, int) ([]SessionSummary, error) {
	return nil, nil
}

// SQLStore 把事件追加到 SQLite 的 agent_events 表。
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore 绑定一个已迁移的数据库；db 为空时返回 Nop，调用方不必判空。
func NewSQLStore(db *sql.DB) Log {
	if db == nil {
		return Nop()
	}
	return &SQLStore{db: db}
}

// Append 追加一条事件并返回分配的 seq。
func (s *SQLStore) Append(ctx context.Context, e Event) (int64, error) {
	payload := e.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	createdAt := e.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_events(session_id, type, payload, created_at) VALUES (?, ?, ?, ?)`,
		e.SessionID, e.Type, string(payload), createdAt.UnixMilli(),
	)
	if err != nil {
		return 0, fmt.Errorf("eventlog: append %s: %w", e.Type, err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("eventlog: last insert id: %w", err)
	}
	return seq, nil
}

// Since 读取某会话在 seq 之后的事件，按 seq 升序；limit<=0 时使用默认上限。
func (s *SQLStore) Since(ctx context.Context, sessionID string, seq int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, session_id, type, payload, created_at FROM agent_events
		 WHERE session_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
		sessionID, seq, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("eventlog: since %s: %w", sessionID, err)
	}
	defer rows.Close()

	out := make([]Event, 0, limit)
	for rows.Next() {
		var (
			e         Event
			payload   string
			createdAt int64
		)
		if err := rows.Scan(&e.Seq, &e.SessionID, &e.Type, &payload, &createdAt); err != nil {
			return nil, fmt.Errorf("eventlog: scan: %w", err)
		}
		e.Payload = json.RawMessage(payload)
		e.CreatedAt = time.UnixMilli(createdAt)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("eventlog: rows: %w", err)
	}
	return out, nil
}

// Tail 读取某会话最近的 limit 条事件，返回时按 seq 升序。
func (s *SQLStore) Tail(ctx context.Context, sessionID string, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, session_id, type, payload, created_at FROM agent_events
		 WHERE session_id = ? ORDER BY seq DESC LIMIT ?`,
		sessionID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("eventlog: tail %s: %w", sessionID, err)
	}
	defer rows.Close()

	out := make([]Event, 0, limit)
	for rows.Next() {
		var (
			e         Event
			payload   string
			createdAt int64
		)
		if err := rows.Scan(&e.Seq, &e.SessionID, &e.Type, &payload, &createdAt); err != nil {
			return nil, fmt.Errorf("eventlog: scan: %w", err)
		}
		e.Payload = json.RawMessage(payload)
		e.CreatedAt = time.UnixMilli(createdAt)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("eventlog: rows: %w", err)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// Sessions 列出最近有事件的会话（默认 20 个，上限 200）。
func (s *SQLStore) Sessions(ctx context.Context, limit int) ([]SessionSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, COUNT(*), MAX(created_at) FROM agent_events
		 GROUP BY session_id ORDER BY MAX(created_at) DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("eventlog: sessions: %w", err)
	}
	defer rows.Close()

	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var (
			item   SessionSummary
			lastAt int64
		)
		if err := rows.Scan(&item.SessionID, &item.Events, &lastAt); err != nil {
			return nil, fmt.Errorf("eventlog: scan sessions: %w", err)
		}
		item.LastAt = time.UnixMilli(lastAt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("eventlog: rows: %w", err)
	}
	return out, nil
}
