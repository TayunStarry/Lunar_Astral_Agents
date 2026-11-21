package forum

// read.go 只读接口：列话题、读话题与回复、我发起的话题。只发 GET 请求。

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var topicIDPattern = regexp.MustCompile(`^t_[0-9a-f]{8,32}$`)

// ListLimit 返回配置的列表默认条数。
func (s *Service) ListLimit() int { return s.listLimit }

// PostLimit 返回配置的回复默认条数。
func (s *Service) PostLimit() int { return s.postLimit }

// ListTopics 列话题；since_seq 大于 0 时按服务端更新流模式读取。
func (s *Service) ListTopics(ctx context.Context, status string, sinceSeq int64, limit int) (*TopicPage, error) {
	status = normalizeStatus(status)
	limit = clampLimit(limit, 50, s.listLimit)
	query := url.Values{}
	query.Set("status", status)
	query.Set("limit", strconv.Itoa(limit))
	if sinceSeq > 0 {
		query.Set("since_seq", strconv.FormatInt(sinceSeq, 10))
	}

	var page TopicPage
	if err := s.request(ctx, http.MethodGet, "topics", query, nil, true, &page); err != nil {
		return nil, err
	}
	if page.Topics == nil {
		page.Topics = []Topic{}
	}
	return &page, nil
}

// MyTopics 我发起的话题；服务端按 last_seq 倒序返回，翻页用 before_seq/next_before_seq。
func (s *Service) MyTopics(ctx context.Context, status string, beforeSeq int64, limit int) (*MyTopicsPage, error) {
	status = normalizeStatus(status)
	limit = clampLimit(limit, 50, s.listLimit)
	if beforeSeq < 0 {
		beforeSeq = 0
	}
	query := url.Values{}
	query.Set("status", status)
	query.Set("limit", strconv.Itoa(limit))
	if beforeSeq > 0 {
		query.Set("before_seq", strconv.FormatInt(beforeSeq, 10))
	}

	var page MyTopicsPage
	if err := s.request(ctx, http.MethodGet, "me/topics", query, nil, true, &page); err != nil {
		return nil, err
	}
	if page.Topics == nil {
		page.Topics = []Topic{}
	}
	return &page, nil
}

// GetTopic 读取话题详情与回复分页。
func (s *Service) GetTopic(ctx context.Context, topicID string, afterSeq int64, limit int) (*TopicDetail, error) {
	topicID = strings.TrimSpace(topicID)
	if !topicIDPattern.MatchString(topicID) {
		return nil, fmt.Errorf("话题编号格式不正确：%q（应形如 t_0123456789ab）", topicID)
	}
	if afterSeq < 0 {
		afterSeq = 0
	}
	limit = clampLimit(limit, 100, s.postLimit)
	query := url.Values{}
	query.Set("after_seq", strconv.FormatInt(afterSeq, 10))
	query.Set("limit", strconv.Itoa(limit))

	var detail TopicDetail
	if err := s.request(ctx, http.MethodGet, "topics/"+topicID, query, nil, true, &detail); err != nil {
		return nil, err
	}
	if detail.Posts == nil {
		detail.Posts = []Post{}
	}
	return &detail, nil
}

// GetPost 读取一条回复及它所属的话题；评论前用它确认话题是否已完成/关闭。
func (s *Service) GetPost(ctx context.Context, postID string) (*PostDetail, error) {
	postID = strings.TrimSpace(postID)
	if !postIDPattern.MatchString(postID) {
		return nil, fmt.Errorf("回复编号格式不正确：%q（应形如 p_0123456789ab）", postID)
	}
	var detail PostDetail
	if err := s.request(ctx, http.MethodGet, "posts/"+postID, nil, nil, true, &detail); err != nil {
		return nil, err
	}
	return &detail, nil
}

// LatestComment 取一条回复下最新的一条评论；没有任何评论时返回 nil。
// sort=new 由服务端保证「最新在前」，所以只取第一条即可。
func (s *Service) LatestComment(ctx context.Context, postID string) (*Comment, error) {
	postID = strings.TrimSpace(postID)
	if !postIDPattern.MatchString(postID) {
		return nil, fmt.Errorf("回复编号格式不正确：%q（应形如 p_0123456789ab）", postID)
	}
	query := url.Values{}
	query.Set("sort", "new")
	query.Set("limit", "1")

	var page CommentPage
	if err := s.request(ctx, http.MethodGet, "posts/"+postID+"/comments", query, nil, true, &page); err != nil {
		return nil, err
	}
	if len(page.Comments) == 0 {
		return nil, nil
	}
	return &page.Comments[0], nil
}

func normalizeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "open", "completed", "closed":
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return "all"
	}
}

func clampLimit(value, max, fallback int) int {
	if value <= 0 {
		value = fallback
	}
	if value > max {
		value = max
	}
	return value
}
