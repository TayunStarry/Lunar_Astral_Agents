package personality

import (
	"database/sql"
	"fmt"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/storage"
)

// EmotionStore 语瞳全局情绪的跨会话持久化。
type EmotionStore struct {
	db *sql.DB
}

func NewEmotionStore() *EmotionStore {
	return &EmotionStore{db: storage.GetDB()}
}

// LoadInto 把上次情绪快照读入目标状态（含 lastUpdate，让衰减接着离线时间继续）。
func (e *EmotionStore) LoadInto(s *EmotionalState) bool {
	if e == nil || e.db == nil || s == nil {
		return false
	}

	var (
		h, en, cal, ex, cu, bo     float64
		updatedStr                 string
		reason                     string
		confidence                 float64
		lastNotedMood, sinceInject float64
		lastInjectedID             int64
	)
	err := e.db.QueryRow(
		`SELECT happiness, energy, calmness, excitement, curiosity, boredom, updated_at,
		        COALESCE(reason, ''), COALESCE(confidence, 0),
		        COALESCE(last_noted_mood, 0.7), COALESCE(since_inject, 0),
		        COALESCE(last_injected_id, 0)
		 FROM bot_emotion WHERE id = 1`,
	).Scan(&h, &en, &cal, &ex, &cu, &bo, &updatedStr, &reason, &confidence, &lastNotedMood, &sinceInject, &lastInjectedID)
	if err != nil {
		if err != sql.ErrNoRows {
			logger.Sugar.Warnw("[情绪持久化] 读取失败", "error", err)
		}
		return false
	}

	lastUpdate, _ := time.ParseInLocation("2006-01-02 15:04:05", updatedStr, time.Local)
	s.Apply(h, en, cal, ex, cu, bo, lastUpdate, reason, confidence, lastNotedMood, sinceInject, lastInjectedID)
	return true
}

// Save 保存当前情绪快照、最近来由与记忆水位。
func (e *EmotionStore) Save(s *EmotionalState) error {
	if e == nil || e.db == nil || s == nil {
		return fmt.Errorf("情绪存储未初始化")
	}
	h, en, cal, ex, cu, bo := s.GetBase()
	reason, confidence, changedAt := s.LastReason()
	lastNotedMood, sinceInject, _ := s.Meta()
	lastInjectedID := s.LastInjectedID()
	if changedAt.IsZero() {
		changedAt = time.Now()
	}
	_, err := e.db.Exec(
		`INSERT INTO bot_emotion
		 (id, happiness, energy, calmness, excitement, curiosity, boredom,
		  reason, confidence, last_noted_mood, since_inject, last_injected_id, updated_at)
		 VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		 happiness = excluded.happiness, energy = excluded.energy, calmness = excluded.calmness,
		 excitement = excluded.excitement, curiosity = excluded.curiosity, boredom = excluded.boredom,
		 reason = excluded.reason, confidence = excluded.confidence,
		 last_noted_mood = excluded.last_noted_mood, since_inject = excluded.since_inject,
		 last_injected_id = excluded.last_injected_id, updated_at = excluded.updated_at`,
		h, en, cal, ex, cu, bo, reason, confidence, lastNotedMood, sinceInject, lastInjectedID,
		changedAt.Format("2006-01-02 15:04:05"),
	)
	if err != nil {
		return fmt.Errorf("保存情绪失败: %w", err)
	}
	return nil
}
