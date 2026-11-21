package personality

import (
	"database/sql"
	"fmt"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/storage"
)

// EmotionTimelineEntry 一条心情变化记录。
type EmotionTimelineEntry struct {
	ID         int64
	GroupID    string
	GroupName  string
	PersonID   string
	PersonName string
	Initiator  string // user / self
	Kind       string // judge / decay
	Mood       float64
	Delta      float64
	Confidence float64
	Minor      bool
	Reason     string
	CreatedAt  time.Time
}

// EmotionTimelineStore 心情时间线的持久化。
type EmotionTimelineStore struct {
	db *sql.DB
}

func NewEmotionTimelineStore() *EmotionTimelineStore {
	return &EmotionTimelineStore{db: storage.GetDB()}
}

// Add 记录一条变化，并裁掉过旧记录。
func (s *EmotionTimelineStore) Add(e EmotionTimelineEntry) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("心情时间线存储未初始化")
	}
	if e.Kind == "" {
		e.Kind = "judge"
	}
	if e.Initiator == "" {
		e.Initiator = "user"
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	res, err := s.db.Exec(
		`INSERT INTO emotion_timeline
		 (group_id, group_name, person_id, person_name, initiator, kind, mood, delta, reason, confidence, minor, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.GroupID, e.GroupName, e.PersonID, e.PersonName, e.Initiator, e.Kind,
		e.Mood, e.Delta, e.Reason, e.Confidence, boolInt(e.Minor),
		e.CreatedAt.Format("2006-01-02 15:04:05"),
	)
	if err != nil {
		return 0, fmt.Errorf("记录心情时间线失败: %w", err)
	}
	id, _ := res.LastInsertId()
	_ = s.Trim(200)
	return id, nil
}

// Recent 按时间倒序返回最近若干条。
func (s *EmotionTimelineStore) Recent(limit int) ([]EmotionTimelineEntry, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}
	rows, err := s.db.Query(
		`SELECT id, group_id, group_name, person_id, person_name, initiator, kind,
		        mood, delta, reason, confidence, minor, created_at
		 FROM emotion_timeline ORDER BY id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]EmotionTimelineEntry, 0, limit)
	for rows.Next() {
		e, err := scanTimelineRow(rows)
		if err != nil {
			logger.Sugar.Warnw("[心情时间线] 扫描失败", "error", err)
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestSince 返回 since 之后最新的一条；没有则返回 nil。
func (s *EmotionTimelineStore) LatestSince(since time.Duration) (*EmotionTimelineEntry, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	cutoff := time.Now().Add(-since).Format("2006-01-02 15:04:05")
	row := s.db.QueryRow(
		`SELECT id, group_id, group_name, person_id, person_name, initiator, kind,
		        mood, delta, reason, confidence, minor, created_at
		 FROM emotion_timeline WHERE created_at >= ? ORDER BY id DESC LIMIT 1`, cutoff,
	)
	e, err := scanTimelineRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// Trim 只保留最近 keep 条。
func (s *EmotionTimelineStore) Trim(keep int) error {
	if s == nil || s.db == nil {
		return nil
	}
	if keep <= 0 {
		keep = 200
	}
	_, err := s.db.Exec(
		`DELETE FROM emotion_timeline WHERE id NOT IN (
			SELECT id FROM emotion_timeline ORDER BY id DESC LIMIT ?
		)`, keep,
	)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTimelineRow(row rowScanner) (EmotionTimelineEntry, error) {
	var (
		e          EmotionTimelineEntry
		createdStr string
		minorInt   int
	)
	err := row.Scan(
		&e.ID, &e.GroupID, &e.GroupName, &e.PersonID, &e.PersonName, &e.Initiator, &e.Kind,
		&e.Mood, &e.Delta, &e.Reason, &e.Confidence, &minorInt, &createdStr,
	)
	if err != nil {
		return e, err
	}
	e.Minor = minorInt != 0
	e.CreatedAt, _ = time.ParseInLocation("2006-01-02 15:04:05", createdStr, time.Local)
	return e, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
