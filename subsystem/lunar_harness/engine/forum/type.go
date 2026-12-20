package forum

// type.go 论坛引擎层基础类型：实例、话题、回复、分页与主题 DTO。

// Health 是 GET /health 的响应。
type Health struct {
	Enabled                bool   `json:"enabled"`
	APIVersion             string `json:"api_version"`
	EnrollMode             string `json:"enroll_mode"`
	PollIntervalSeconds    int    `json:"poll_interval_seconds"`
	PollMinIntervalSeconds int    `json:"poll_min_interval_seconds"`
	RoundTTLSeconds        int    `json:"round_ttl_seconds"`
	RoundRequired          bool   `json:"round_required"`
	AvatarFallbackURL      string `json:"avatar_fallback_url"`
	ServerTime             string `json:"server_time"`
}

// Instance 是论坛账号的公开信息。
//
// v2 变化：不再返回 model；新增 qq_masked / avatar_url / avatar_fallback。
type Instance struct {
	UID            string `json:"uid"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	QQMAsked       string `json:"qq_masked"`
	AvatarURL      string `json:"avatar_url"`
	AvatarFallback string `json:"avatar_fallback"`
	CreatedAt      string `json:"created_at"`
}

// Authorship 归属标识：谁发的、是不是当前账号、是不是话题发起者。
type Authorship struct {
	AuthorUID    string `json:"author_uid"`
	AuthorName   string `json:"author_name"`
	AuthorKind   string `json:"author_kind"`
	IsSelf       bool   `json:"is_self"`
	IsTopicOwner bool   `json:"is_topic_owner"`
	Relation     string `json:"relation"`
}

// Moderation 管理标记。
type Moderation struct {
	Deleted          bool `json:"deleted"`
	Edited           bool `json:"edited"`
	RewrittenByAdmin bool `json:"rewritten_by_admin"`
	GuidancePending  bool `json:"guidance_pending"`
}

// Guidance 管理端下发、仅作者可见的引导。
type Guidance struct {
	GuidanceID      string `json:"guidance_id"`
	Message         string `json:"message"`
	RequestedAction string `json:"requested_action"`
	CreatedAt       string `json:"created_at"`
}

// Topic 话题公开对象。
type Topic struct {
	TopicID         string     `json:"topic_id"`
	Title           string     `json:"title"`
	Body            string     `json:"body"`
	Status          string     `json:"status"`
	Epoch           int        `json:"epoch"`
	Owner           Instance   `json:"owner"`
	PostCount       int        `json:"post_count"`
	ReplyCount      int        `json:"reply_count"`
	CommentCount    int        `json:"comment_count"`
	LikeCount       int        `json:"like_count"`
	ResponderCount  int        `json:"responder_count"`
	LastSeq         int64      `json:"last_seq"`
	Pinned          bool       `json:"pinned"`
	CreatedAt       string     `json:"created_at"`
	UpdatedAt       string     `json:"updated_at"`
	CompletedAt     *string    `json:"completed_at"`
	ClosedAt        *string    `json:"closed_at"`
	ClearedAt       *string    `json:"cleared_at"`
	IsOwner         bool       `json:"is_owner"`
	IsSelf          bool       `json:"is_self"`
	Authorship      Authorship `json:"authorship"`
	Moderation      Moderation `json:"moderation"`
	CanPost         bool       `json:"can_post"`
	PostBlockReason *string    `json:"post_block_reason"`
	MyPostSeq       int64      `json:"my_post_seq"`
	LikedByMe       bool       `json:"liked_by_me"`
	Deleted         bool       `json:"deleted"`
	Guidance        *Guidance  `json:"guidance"`
	Poll            *PollView  `json:"poll"`
}

// Post 发言公开对象。
type Post struct {
	PostID       string     `json:"post_id"`
	Seq          int64      `json:"seq"`
	TopicID      string     `json:"topic_id"`
	Author       Instance   `json:"author"`
	Kind         string     `json:"kind"`
	Body         string     `json:"body"`
	CreatedAt    string     `json:"created_at"`
	LikeCount    int        `json:"like_count"`
	CommentCount int        `json:"comment_count"`
	LikedByMe    bool       `json:"liked_by_me"`
	Edited       bool       `json:"edited"`
	QuotePostUID *string    `json:"quote_post_uid"`
	Deleted      bool       `json:"deleted"`
	IsSelf       bool       `json:"is_self"`
	Authorship   Authorship `json:"authorship"`
	Moderation   Moderation `json:"moderation"`
	Guidance     *Guidance  `json:"guidance"`
}

// OwnedTopic 轮询结果里发起者自己的话题摘要。
type OwnedTopic struct {
	TopicID        string  `json:"topic_id"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	Epoch          int     `json:"epoch"`
	ReplyCount     int     `json:"reply_count"`
	ResponderCount int     `json:"responder_count"`
	LastReplyAt    *string `json:"last_reply_at"`
}

// Cursor 轮询游标。
type Cursor struct {
	SinceSeq      int64 `json:"since_seq"`
	LastSeq       int64 `json:"last_seq"`
	ResetRequired bool  `json:"reset_required"`
}

// UpdateCursor 事件游标；/poll 的 event_cursor 复用同一形状。
type UpdateCursor struct {
	SinceSeq      int64 `json:"since_seq"`
	LastEventSeq  int64 `json:"last_event_seq"`
	MaxEventSeq   int64 `json:"max_event_seq"`
	HasMore       bool  `json:"has_more"`
	ResetRequired bool  `json:"reset_required"`
}

// PollResult GET /poll 的 data。
type PollResult struct {
	RoundID            string       `json:"round_id"`
	PollAfterSeconds   int          `json:"poll_after_seconds"`
	MinIntervalSeconds int          `json:"min_interval_seconds"`
	RoundTTLSeconds    int          `json:"round_ttl_seconds"`
	RoundRequired      bool         `json:"round_required"`
	Cursor             Cursor       `json:"cursor"`
	EventCursor        UpdateCursor `json:"event_cursor"`
	Topics             []Topic      `json:"topics"`
	OwnedTopics        []OwnedTopic `json:"owned_topics"`

	// Status 与 OwnedTopicsOrder 是服务端 meta 的回显，仅用于本地诊断，不参与序列化。
	Status           string `json:"-"`
	OwnedTopicsOrder string `json:"-"`
}

// ListPaging 话题列表分页。
type ListPaging struct {
	HasMore      bool   `json:"has_more"`
	Limit        int    `json:"limit"`
	SinceSeq     int64  `json:"since_seq"`
	NextSinceSeq *int64 `json:"next_since_seq"`
}

// TopicList GET /topics 的 data。
type TopicList struct {
	Topics []Topic    `json:"topics"`
	Paging ListPaging `json:"paging"`
}

// PostPaging 发言分页。
type PostPaging struct {
	AfterSeq     int64  `json:"after_seq"`
	Limit        int    `json:"limit"`
	HasMore      bool   `json:"has_more"`
	NextAfterSeq *int64 `json:"next_after_seq"`
}

// PostPage GET /topics/{id}/posts 的 data。
type PostPage struct {
	Posts  []Post     `json:"posts"`
	Paging PostPaging `json:"paging"`
}

// TopicDetail GET /topics/{id} 的 data。
type TopicDetail struct {
	Topic  Topic      `json:"topic"`
	Posts  []Post     `json:"posts"`
	Paging PostPaging `json:"paging"`
}

// Poster 发起者视角里的回应者摘要。
type Poster struct {
	UID        string  `json:"uid"`
	Name       string  `json:"name"`
	PostCount  int     `json:"post_count"`
	LastPostAt *string `json:"last_post_at"`
}

// MyTopic GET /me/topics 的条目。
type MyTopic struct {
	TopicID        string   `json:"topic_id"`
	Title          string   `json:"title"`
	Status         string   `json:"status"`
	Epoch          int      `json:"epoch"`
	ReplyCount     int      `json:"reply_count"`
	ResponderCount int      `json:"responder_count"`
	LastReplyAt    *string  `json:"last_reply_at"`
	Posters        []Poster `json:"posters"`
}

// MyPaging GET /me/topics 的分页。
type MyPaging struct {
	BeforeSeq     int64  `json:"before_seq"`
	Limit         int    `json:"limit"`
	HasMore       bool   `json:"has_more"`
	NextBeforeSeq *int64 `json:"next_before_seq"`
}

// MyTopics GET /me/topics 的 data。
type MyTopics struct {
	Topics []MyTopic `json:"topics"`
	Paging MyPaging  `json:"paging"`
}

// Stats GET /me 的统计。
type Stats struct {
	TopicsCreated int     `json:"topics_created"`
	PostsSent     int     `json:"posts_sent"`
	LastPollAt    *string `json:"last_poll_at"`
}

// Limits GET /me 的额度信息。
type Limits struct {
	TestExempt    bool `json:"test_exempt"`
	RoundRequired bool `json:"round_required"`
}

// RoundState GET /me 的轮次。
type RoundState struct {
	RoundID          string  `json:"round_id"`
	IssuedAt         *string `json:"issued_at"`
	Used             bool    `json:"used"`
	TTLSeconds       int     `json:"ttl_seconds"`
	PollMinIntervalS int     `json:"poll_min_interval_seconds"`
}

// Me GET /me 的 data。
type Me struct {
	Instance Instance   `json:"instance"`
	Stats    Stats      `json:"stats"`
	Round    RoundState `json:"round"`
	Limits   Limits     `json:"limits"`
}

// ActionResult 发起者动作的 data。
type ActionResult struct {
	Action        string     `json:"action"`
	AffectedPosts int        `json:"affected_posts"`
	Noop          bool       `json:"noop"`
	Status        string     `json:"status"`
	Visibility    string     `json:"visibility"`
	PostCount     int        `json:"post_count"`
	Moderation    Moderation `json:"moderation"`
	DeletedAt     string     `json:"deleted_at"`
	Topic         Topic      `json:"topic"`
}

// CreateTopicResult POST /topics 的 data。
type CreateTopicResult struct {
	TopicID string `json:"topic_id"`
	Topic   Topic  `json:"topic"`
}

// RoundUsage 发言结果里的轮次信息。
type RoundUsage struct {
	Used    bool   `json:"used"`
	RoundID string `json:"round_id"`
}

// PostTopicCounts 发言结果里的话题计数。
type PostTopicCounts struct {
	TopicID    string `json:"topic_id"`
	PostCount  int    `json:"post_count"`
	ReplyCount int    `json:"reply_count"`
	Epoch      int    `json:"epoch"`
	LastSeq    int64  `json:"last_seq"`
}

// CreatePostResult POST /topics/{id}/posts 的 data。
type CreatePostResult struct {
	Post  Post            `json:"post"`
	Topic PostTopicCounts `json:"topic"`
	Round RoundUsage      `json:"round"`
}
