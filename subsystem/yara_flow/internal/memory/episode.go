package memory

import (
	"context"
	"strings"
	"time"
)

// EpisodeInput 系统侧直接写入的一条情景（心灵日记 / 生活活动），不经过对话抽取。
type EpisodeInput struct {
	Scope         Scope
	Topic         string
	Summary       string
	Ref           string // 来源引用，写入 title_src 便于回溯
	Importance    float64
	EventTS       time.Time
	SubjectRole   string // human / bot
	OwnerPersonID string
}

// SaveEpisode 写入一条系统情景并异步建向量。
// 同一 (scope, summary) 重复写入只合并时间与来源，不新增行。
func (m *Memory) SaveEpisode(ctx context.Context, in EpisodeInput) (int64, error) {
	summary := strings.TrimSpace(in.Summary)
	scopeID := in.Scope.String()
	if scopeID == "" || summary == "" {
		return 0, nil
	}

	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return 0, ErrClosed
	}

	now := m.now()
	eventTS := in.EventTS.UnixMilli()
	if in.EventTS.IsZero() {
		eventTS = now.UnixMilli()
	}
	importance := in.Importance
	if importance <= 0 {
		importance = 0.5
	}
	if importance > 1 {
		importance = 1
	}
	role := strings.TrimSpace(in.SubjectRole)
	if role == "" {
		role = "bot"
	}

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	id, err := m.upsertEpisodeTx(tx, episodeCandidate{
		ScopeID:       scopeID,
		Topic:         strings.TrimSpace(in.Topic),
		Summary:       summary,
		EventTS:       eventTS,
		Importance:    importance,
		SubjectRole:   role,
		OwnerPersonID: strings.TrimSpace(in.OwnerPersonID),
		Kind:          "psyche",
		TitleSrc:      strings.TrimSpace(in.Ref),
	}, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	m.indexAsync(KindEpisode, id, summary)
	return id, nil
}
