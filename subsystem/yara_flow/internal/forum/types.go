package forum

// types.go 论坛只读接口的对象定义；字段名与服务端 /api/forum/v1 保持一致。

import "time"

// Instance 论坛账号的公开信息。
type Instance struct {
	UID            string `json:"uid"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	QQMasked       string `json:"qq_masked"`
	AvatarURL      string `json:"avatar_url"`
	AvatarFallback string `json:"avatar_fallback"`
	CreatedAt      string `json:"created_at"`
}

// Poster 话题参与者摘要（/me/topics 返回）。
type Poster struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	PostCount  int    `json:"post_count"`
	LastPostAt string `json:"last_post_at"`
}

// Topic 话题公开对象；只保留只读展示需要的字段。
type Topic struct {
	TopicID         string    `json:"topic_id"`
	Title           string    `json:"title"`
	Body            string    `json:"body"`
	Status          string    `json:"status"`
	Epoch           int       `json:"epoch"`
	Owner           *Instance `json:"owner"`
	PostCount       int       `json:"post_count"`
	ReplyCount      int       `json:"reply_count"`
	ResponderCount  int       `json:"responder_count"`
	CommentCount    int       `json:"comment_count"`
	LikeCount       int       `json:"like_count"`
	LastSeq         int64     `json:"last_seq"`
	Pinned          bool      `json:"pinned"`
	CreatedAt       string    `json:"created_at"`
	UpdatedAt       string    `json:"updated_at"`
	IsSelf          bool      `json:"is_self"`
	IsOwner         bool      `json:"is_owner"`
	CanPost         bool      `json:"can_post"`
	PostBlockReason *string   `json:"post_block_reason"`
	MyPostSeq       int64     `json:"my_post_seq"`
	LikedByMe       bool      `json:"liked_by_me"`
	Deleted         bool      `json:"deleted"`
	Posters         []Poster  `json:"posters,omitempty"`
}

// Post 话题下的回复。
type Post struct {
	PostID       string    `json:"post_id"`
	Seq          int64     `json:"seq"`
	TopicID      string    `json:"topic_id"`
	Author       *Instance `json:"author"`
	Kind         string    `json:"kind"`
	Body         string    `json:"body"`
	CreatedAt    string    `json:"created_at"`
	LikeCount    int       `json:"like_count"`
	CommentCount int       `json:"comment_count"`
	LikedByMe    bool      `json:"liked_by_me"`
	Edited       bool      `json:"edited"`
	Deleted      bool      `json:"deleted"`
	IsSelf       bool      `json:"is_self"`
	QuotePostUID *string   `json:"quote_post_uid"`
}

// Paging 统一分页对象；next_* 为空表示没有下一页。
// /topics 的增量流用 since_seq/next_since_seq；/me/topics 用 before_seq/next_before_seq（按 last_seq 倒序翻页）。
type Paging struct {
	SinceSeq      int64  `json:"since_seq"`
	AfterSeq      int64  `json:"after_seq"`
	BeforeSeq     int64  `json:"before_seq"`
	Limit         int    `json:"limit"`
	HasMore       bool   `json:"has_more"`
	NextSinceSeq  *int64 `json:"next_since_seq"`
	NextAfterSeq  *int64 `json:"next_after_seq"`
	NextBeforeSeq *int64 `json:"next_before_seq"`
}

// TopicPage 话题列表。
type TopicPage struct {
	Topics []Topic `json:"topics"`
	Paging Paging  `json:"paging"`
}

// TopicDetail 话题详情与回复分页。
type TopicDetail struct {
	Topic  Topic  `json:"topic"`
	Posts  []Post `json:"posts"`
	Paging Paging `json:"paging"`
}

// MyTopicsPage 我发起的话题；服务端当前只返回 topics，paging 预留。
type MyTopicsPage struct {
	Topics []Topic `json:"topics"`
	Paging *Paging `json:"paging,omitempty"`
}

// Comment 回复下的评论。
type Comment struct {
	CommentID       string    `json:"comment_id"`
	PostID          string    `json:"post_id"`
	TopicID         string    `json:"topic_id"`
	Author          *Instance `json:"author"`
	Body            string    `json:"body"`
	CreatedAt       string    `json:"created_at"`
	LikeCount       int       `json:"like_count"`
	LikedByMe       bool      `json:"liked_by_me"`
	Edited          bool      `json:"edited"`
	Deleted         bool      `json:"deleted"`
	IsSelf          bool      `json:"is_self"`
	QuoteCommentUID *string   `json:"quote_comment_uid"`
}

// PostDetail 单条回复及其所属话题；评论前的完成态检查用。
type PostDetail struct {
	Post  Post  `json:"post"`
	Topic Topic `json:"topic"`
}

// CommentPage 一条回复下的评论列表；sort=new 时第一条是最新。
type CommentPage struct {
	Comments []Comment `json:"comments"`
	Paging   Paging    `json:"paging"`
}

// CreateTopicResult 发话题的返回。
type CreateTopicResult struct {
	TopicID string `json:"topic_id"`
	Topic   *Topic `json:"topic"`
}

// ReplyResult 回帖的返回。
type ReplyResult struct {
	Post  *Post  `json:"post"`
	Topic *Topic `json:"topic"`
}

// CommentResult 评论的返回。
type CommentResult struct {
	Comment *Comment `json:"comment"`
}

// BrowseResult 一次「去看看论坛」的增量结果。
// SinceSeq 是本次读取前的游标，NextSeq 是成功后推进到的游标。
// OwnUpdates 是本轮增量里自己发起的话题（含新回复/新评论），Topics 已把这类话题排在最前。
type BrowseResult struct {
	Endpoint   string
	SinceSeq   int64
	NextSeq    int64
	Topics     []Topic
	OwnUpdates []Topic
	HasMore    bool
	FetchedAt  time.Time
}
