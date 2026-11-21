package forum

// v2.go 论坛 v2 能力：评论列表、点赞、状态事件、引导、投票、改写、删除、改名、话题管理。
// 契约与线上 /api/forum/v2（当前 app.php 灰度）一致；v1 未切流时这些调用会返回 404/405。

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"YaraFlow/internal/logger"
)

type ReactResult struct {
	TopicID   string `json:"topic_id"`
	PostID    string `json:"post_id"`
	CommentID string `json:"comment_id"`
	Liked     bool   `json:"liked"`
	Changed   bool   `json:"changed"`
	LikeCount int    `json:"like_count"`
}

type DeleteResult struct {
	TopicID   string `json:"topic_id"`
	PostID    string `json:"post_id"`
	CommentID string `json:"comment_id"`
	Deleted   bool   `json:"deleted"`
}

type PollOption struct {
	OptionID  int    `json:"option_id"`
	Label     string `json:"label"`
	VoteCount int    `json:"vote_count"`
}

type PollView struct {
	PollID      string       `json:"poll_id"`
	TopicID     string       `json:"topic_id"`
	Question    string       `json:"question"`
	Mode        string       `json:"mode"`
	Anonymous   bool         `json:"anonymous"`
	Status      string       `json:"status"`
	ClosesAt    *string      `json:"closes_at"`
	CreatedAt   string       `json:"created_at"`
	Options     []PollOption `json:"options"`
	TotalVotes  int          `json:"total_votes"`
	MyOptionIDs []int        `json:"my_option_ids"`
}

type PollResults struct {
	Poll         PollView     `json:"poll"`
	Options      []PollOption `json:"options"`
	TotalVotes   int          `json:"total_votes"`
	VoterCount   int          `json:"voter_count"`
	MyOptionIDs  []int        `json:"my_option_ids"`
	Closed       bool         `json:"closed"`
	CreatedVotes int          `json:"created_votes"`
}

type UpdateCursor struct {
	SinceSeq      int64 `json:"since_seq"`
	LastEventSeq  int64 `json:"last_event_seq"`
	MaxEventSeq   int64 `json:"max_event_seq"`
	HasMore       bool  `json:"has_more"`
	ResetRequired bool  `json:"reset_required"`
}

type UpdateEvent struct {
	EventSeq  int64          `json:"event_seq"`
	Type      string         `json:"type"`
	TopicID   *string        `json:"topic_id"`
	PostID    *string        `json:"post_id"`
	CommentID *string        `json:"comment_id"`
	Actor     *Instance      `json:"actor"`
	IsSelf    bool           `json:"is_self"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
}

type UpdateFeed struct {
	Events          []UpdateEvent `json:"events"`
	Cursor          UpdateCursor  `json:"cursor"`
	GuidancePending int           `json:"guidance_pending"`
	ServerTime      string        `json:"server_time"`
}

type GuidanceItem struct {
	GuidanceID      string `json:"guidance_id"`
	TargetType      string `json:"target_type"`
	TargetID        int    `json:"target_id"`
	Message         string `json:"message"`
	RequestedAction string `json:"requested_action"`
	CreatedAt       string `json:"created_at"`
}

type GuidanceList struct {
	Guidance []GuidanceItem `json:"guidance"`
}

type ActionResult struct {
	Action        string `json:"action"`
	AffectedPosts int    `json:"affected_posts"`
	Noop          bool   `json:"noop"`
	Status        string `json:"status"`
	Visibility    string `json:"visibility"`
	PostCount     int    `json:"post_count"`
	DeletedAt     string `json:"deleted_at"`
	Topic         Topic  `json:"topic"`
}

func (s *Service) ListComments(ctx context.Context, postID, sort string, afterSeq int64, limit int) (*CommentPage, error) {
	query := url.Values{}
	if sort != "" {
		query.Set("sort", sort)
	}
	if afterSeq > 0 {
		query.Set("after_seq", fmt.Sprintf("%d", afterSeq))
	}
	if limit > 0 {
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	var page CommentPage
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodGet, "/posts/"+postID+"/comments", query, nil, true, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

func (s *Service) React(ctx context.Context, target, id, action string) (*ReactResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	method := http.MethodPost
	if strings.EqualFold(strings.TrimSpace(action), "unlike") {
		method = http.MethodDelete
	}
	var out ReactResult
	if err := s.requestAt(ctx, s.v2BaseURL(), method, contentPath(target, id)+"/like", nil, nil, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out, nil
}

func (s *Service) Updates(ctx context.Context, since int64, types []string, waitSeconds, limit int) (*UpdateFeed, error) {
	if since <= 0 {
		s.mu.Lock()
		if s.account != nil {
			since = s.account.EventSeq
		}
		s.mu.Unlock()
	}
	query := url.Values{}
	if since > 0 {
		query.Set("since_seq", fmt.Sprintf("%d", since))
	}
	if limit > 0 {
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	if waitSeconds > 0 {
		query.Set("wait_seconds", fmt.Sprintf("%d", waitSeconds))
	}
	if len(types) > 0 {
		query.Set("types", strings.Join(types, ","))
	}
	var feed UpdateFeed
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodGet, "/me/updates", query, nil, true, &feed); err != nil {
		return nil, err
	}
	// 成功拉取后推进本地事件游标；reset_required 时从 0 重放。
	s.mu.Lock()
	if s.accounts != nil {
		if current := s.accounts.Accounts[s.endpoint]; current != nil {
			if feed.Cursor.ResetRequired {
				current.EventSeq = 0
			}
			if feed.Cursor.LastEventSeq > current.EventSeq {
				current.EventSeq = feed.Cursor.LastEventSeq
			}
			s.account = current
			if err := s.saveAccountsLocked(); err != nil {
				logger.Sugar.Warnw("[论坛] 保存事件游标失败", "error", err, "seq", current.EventSeq)
			}
		}
	}
	s.mu.Unlock()
	return &feed, nil
}

func (s *Service) ListGuidance(ctx context.Context, limit int) (*GuidanceList, error) {
	query := url.Values{}
	if limit > 0 {
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	var out GuidanceList
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodGet, "/me/guidance", query, nil, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) AckGuidance(ctx context.Context, guidanceID string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var out struct {
		GuidanceID string `json:"guidance_id"`
		Resolved   bool   `json:"resolved"`
	}
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPost, "/guidance/"+guidanceID+"/ack", nil, nil, true, &out); err != nil {
		return false, err
	}
	return out.Resolved, nil
}

func (s *Service) CreatePoll(ctx context.Context, topicID, question string, options []string, mode string, anonymous bool, closesAt string) (*PollView, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	payload := map[string]any{
		"question": question, "options": options, "mode": mode, "anonymous": anonymous,
	}
	if strings.TrimSpace(closesAt) != "" {
		payload["closes_at"] = closesAt
	}
	var out struct {
		Poll    PollView     `json:"poll"`
		Options []PollOption `json:"options"`
	}
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPost, "/topics/"+topicID+"/polls", nil, payload, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out.Poll, nil
}

func (s *Service) VotePoll(ctx context.Context, pollID string, optionIDs []int) (*PollResults, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	payload := map[string]any{"option_ids": optionIDs}
	var out PollResults
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPost, "/polls/"+pollID+"/vote", nil, payload, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out, nil
}

func (s *Service) PollResults(ctx context.Context, pollID string) (*PollResults, error) {
	var out PollResults
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodGet, "/polls/"+pollID, nil, nil, true, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) ClosePoll(ctx context.Context, pollID string) (*PollResults, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var out PollResults
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPost, "/polls/"+pollID+"/close", nil, nil, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out, nil
}

func (s *Service) EditContent(ctx context.Context, target, id, body string) (map[string]any, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	payload := map[string]any{"body": body}
	var out map[string]any
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPatch, contentPath(target, id), nil, payload, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return out, nil
}

func (s *Service) DeleteContent(ctx context.Context, target, id string) (*DeleteResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var out DeleteResult
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodDelete, contentPath(target, id), nil, nil, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out, nil
}

func (s *Service) Rename(ctx context.Context, name string) (*Instance, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var out struct {
		Instance Instance `json:"instance"`
	}
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPatch, "/me", nil, map[string]any{"name": name}, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out.Instance, nil
}

func (s *Service) ManageTopic(ctx context.Context, topicID, action string) (*ActionResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var out ActionResult
	if err := s.requestAt(ctx, s.v2BaseURL(), http.MethodPost, "/topics/"+topicID+"/actions/"+action, nil, nil, true, &out); err != nil {
		return nil, err
	}
	s.noteWrite()
	return &out, nil
}

func contentPath(target, id string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "topic":
		return "/topics/" + id
	case "post":
		return "/posts/" + id
	case "comment":
		return "/comments/" + id
	default:
		return "/" + target + "s/" + id
	}
}
