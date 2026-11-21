package personality

import (
	"database/sql"
	"fmt"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/storage"
)

// EmotionEvent 一次情绪波动的"台账"：记录发生了什么、和谁、在哪个群，供心情差时解释原委。
type EmotionEvent struct {
	ID         int64
	Kind       string // 分类：conflict(争吵) / scolded(被凶) / upset(低落) 等
	PersonName string // 引起情绪的另一方
	GroupName  string // 发生时所在的群
	Platform   string
	Snippet    string // 起因片段（尽量短）
	Emotion    string // 情绪标签
	CreatedAt  time.Time
}

// EmotionEventStore 持久化情绪事件，跨群跨会话记忆"最近为什么不开心"。
type EmotionEventStore struct {
	db *sql.DB
}

func NewEmotionEventStore() *EmotionEventStore {
	return &EmotionEventStore{db: storage.GetDB()}
}

// AddEvent 记录一条情绪事件，并顺手裁掉过旧的记录，只留最近 keep 条。
func (s *EmotionEventStore) AddEvent(ev EmotionEvent) error {
	if s.db == nil {
		return fmt.Errorf("事件存储未初始化")
	}
	snippet := []rune(ev.Snippet)
	if len(snippet) > 48 {
		ev.Snippet = string(snippet[:48])
	}
	now := time.Now()
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = now
	}
	_, err := s.db.Exec(
		`INSERT INTO emotion_events (kind, person_name, group_name, platform, snippet, emotion, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.Kind, ev.PersonName, ev.GroupName, ev.Platform, ev.Snippet, ev.Emotion,
		ev.CreatedAt.Format("2006-01-02 15:04:05"),
	)
	if err != nil {
		return fmt.Errorf("记录情绪事件失败: %w", err)
	}
	return s.Trim(20)
}

// RecentNegative 返回最近若干条负向情绪事件（按时间倒序），用于解释"为什么不开心"。
func (s *EmotionEventStore) RecentNegative(limit int) ([]EmotionEvent, error) {
	if s.db == nil {
		return nil, fmt.Errorf("事件存储未初始化")
	}
	if limit <= 0 {
		limit = 1
	}
	rows, err := s.db.Query(
		`SELECT id, kind, person_name, group_name, platform, snippet, emotion, created_at
		 FROM emotion_events WHERE kind IN ('conflict','scolded','upset')
		 ORDER BY id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []EmotionEvent
	for rows.Next() {
		var e EmotionEvent
		var createdStr string
		if err := rows.Scan(&e.ID, &e.Kind, &e.PersonName, &e.GroupName, &e.Platform, &e.Snippet, &e.Emotion, &createdStr); err != nil {
			logger.Sugar.Warnw("[情绪事件] 扫描失败", "error", err)
			continue
		}
		e.CreatedAt, _ = time.ParseInLocation("2006-01-02 15:04:05", createdStr, time.Local)
		events = append(events, e)
	}
	return events, nil
}

// Trim 只保留最近 keep 条事件，删掉更旧的，防止台账无限增长。
func (s *EmotionEventStore) Trim(keep int) error {
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(
		`DELETE FROM emotion_events WHERE id NOT IN (
			SELECT id FROM emotion_events ORDER BY id DESC LIMIT ?
		)`, keep,
	)
	return err
}
