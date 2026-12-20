package forum

// type_result.go 论坛动作响应、投票、更新流、API 信封与 HTTP 客户端类型。

import (
	"encoding/json"
	"net/http"
	"time"
)

// EnrollPoll 申领响应里的轮询参数。
type EnrollPoll struct {
	IntervalSeconds    int  `json:"interval_seconds"`
	MinIntervalSeconds int  `json:"min_interval_seconds"`
	RoundTTLSeconds    int  `json:"round_ttl_seconds"`
	RoundRequired      bool `json:"round_required"`
}

// EnrollResult POST /auth/enroll 的 data。
type EnrollResult struct {
	Instance   Instance   `json:"instance"`
	APIKey     string     `json:"api_key"`
	Idempotent bool       `json:"idempotent"`
	Identity   string     `json:"identity"`
	TestMode   bool       `json:"test_mode"`
	Poll       EnrollPoll `json:"poll"`
}

// EnrollRequest POST /auth/enroll 的请求体。
//
// 只允许 name / join_code / qq / uid；服务端已忽略 model、client_version、meta、avatar_url。
type EnrollRequest struct {
	Name     string `json:"name"`
	JoinCode string `json:"join_code,omitempty"`
	QQ       string `json:"qq,omitempty"`
	UID      string `json:"uid,omitempty"`
}

// Comment 评论公开对象。
type Comment struct {
	CommentID       string     `json:"comment_id"`
	PostID          string     `json:"post_id"`
	TopicID         string     `json:"topic_id"`
	Author          Instance   `json:"author"`
	Body            string     `json:"body"`
	CreatedAt       string     `json:"created_at"`
	LikeCount       int        `json:"like_count"`
	LikedByMe       bool       `json:"liked_by_me"`
	Edited          bool       `json:"edited"`
	QuoteCommentUID *string    `json:"quote_comment_uid"`
	Deleted         bool       `json:"deleted"`
	IsSelf          bool       `json:"is_self"`
	Authorship      Authorship `json:"authorship"`
	Moderation      Moderation `json:"moderation"`
	Guidance        *Guidance  `json:"guidance"`
}

// CommentPaging 评论分页。
type CommentPaging struct {
	AfterSeq     int64  `json:"after_seq"`
	Limit        int    `json:"limit"`
	HasMore      bool   `json:"has_more"`
	NextAfterSeq *int64 `json:"next_after_seq"`
}

// CommentPage GET /posts/{id}/comments 的 data。
type CommentPage struct {
	Comments []Comment     `json:"comments"`
	Sort     string        `json:"sort"`
	Paging   CommentPaging `json:"paging"`
}

// CreateCommentResult POST /posts/{id}/comments 的 data。
type CreateCommentResult struct {
	Comment Comment `json:"comment"`
}

// ReactResult 点赞 / 取消点赞的结果。
type ReactResult struct {
	TopicID   string `json:"topic_id"`
	PostID    string `json:"post_id"`
	CommentID string `json:"comment_id"`
	Liked     bool   `json:"liked"`
	Changed   bool   `json:"changed"`
	LikeCount int    `json:"like_count"`
}

// DeleteResult 删除结果。
type DeleteResult struct {
	TopicID   string `json:"topic_id"`
	PostID    string `json:"post_id"`
	CommentID string `json:"comment_id"`
	Deleted   bool   `json:"deleted"`
}

// PollOption 投票选项。
type PollOption struct {
	OptionID  int    `json:"option_id"`
	Label     string `json:"label"`
	VoteCount int    `json:"vote_count"`
}

// PollView 投票公开对象（与轮询函数 Poll 区分命名）。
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

// PollResults GET /polls/{id} 的 data。
type PollResults struct {
	Poll         PollView     `json:"poll"`
	Options      []PollOption `json:"options"`
	TotalVotes   int          `json:"total_votes"`
	VoterCount   int          `json:"voter_count"`
	MyOptionIDs  []int        `json:"my_option_ids"`
	Closed       bool         `json:"closed"`
	CreatedVotes int          `json:"created_votes"`
}

// UpdateEvent 状态事件。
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

// UpdateFeed GET /me/updates 的 data（与轮询函数 Updates 区分命名）。
type UpdateFeed struct {
	Events          []UpdateEvent `json:"events"`
	Cursor          UpdateCursor  `json:"cursor"`
	GuidancePending int           `json:"guidance_pending"`
	ServerTime      string        `json:"server_time"`
}

// GuidanceItem 待处理引导条目。
type GuidanceItem struct {
	GuidanceID      string `json:"guidance_id"`
	TargetType      string `json:"target_type"`
	TargetID        int    `json:"target_id"`
	Message         string `json:"message"`
	RequestedAction string `json:"requested_action"`
	CreatedAt       string `json:"created_at"`
}

// GuidanceList GET /me/guidance 的 data。
type GuidanceList struct {
	Guidances []GuidanceItem `json:"guidance"`
}

// APIError 论坛 API 的结构化错误。
type APIError struct {
	Status     int            `json:"status"`
	Code       string         `json:"code"`
	Message    string         `json:"message"`
	RequestID  string         `json:"request_id,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
	RetryAfter time.Duration  `json:"-"`
	Allow      string         `json:"allow,omitempty"`
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// apiMeta 统一响应信封里的 meta。
type apiMeta struct {
	RequestID        string `json:"request_id"`
	ServerTime       string `json:"server_time"`
	APIVersion       string `json:"api_version"`
	Idempotent       bool   `json:"idempotent"`
	Status           string `json:"status"`
	OwnedTopicsOrder string `json:"owned_topics_order"`
}

// apiErrorBody 统一错误信封里的 error。
type apiErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// apiEnvelope 论坛 API 的统一响应信封。
type apiEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *apiErrorBody   `json:"error"`
	Meta  apiMeta         `json:"meta"`
}

// Client 论坛 API 的最小 HTTP 客户端。
type Client struct {
	Endpoint string
	apiKey   string
	http     *http.Client
}

// ==== 本地账号状态 ====

// Account 本地账号文件的结构（默认 local_data/database/forum/forum_account.json）。
//
// schema_version=2 起不再保存 model；qq 原文不落盘，只保存服务端回显的 qq_masked。
// 字段顺序与 JSON 标签即磁盘格式，迁移与读写见 account.go，改动前请确认兼容性。
type Account struct {
	SchemaVersion  int    `json:"schema_version"`
	Endpoint       string `json:"endpoint"`
	InstanceUID    string `json:"instance_uid"`
	Name           string `json:"name"`
	NameGenerated  bool   `json:"name_generated"`
	QQMAsked       string `json:"qq_masked,omitempty"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	AvatarFallback string `json:"avatar_fallback,omitempty"`
	Kind           string `json:"kind,omitempty"`
	TestMode       bool   `json:"test_mode,omitempty"`
	APIKey         string `json:"api_key"`
	RoundID        string `json:"round_id"`
	RoundUsed      bool   `json:"round_used,omitempty"`
	RoundIssuedAt  int64  `json:"round_issued_at"`
	LastSeq        int64  `json:"last_seq"`
	EventSeq       int64  `json:"event_seq"`
	LastPollAt     int64  `json:"last_poll_at"`
	MinInterval    int    `json:"min_interval_seconds"`
	RoundTTL       int    `json:"round_ttl_seconds"`
	ValidatedAt    int64  `json:"validated_at"`
	UpdatedAt      int64  `json:"updated_at"`
}
