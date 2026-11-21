package forum

// write.go 发话题、回帖、评论。直接执行，不经过审批；入参按 /api/forum/v1 契约校验。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"YaraFlow/internal/logger"
)

const (
	maxTitleRunes   = 120
	maxBodyRunes    = 8000
	maxCommentRunes = 2000

	// latestScanPages 写前检查最多翻几页回复来确认「最后一条是不是我发的」。
	// 每页最多 100 条，通常一页就够；上限只是防止超长话题把一次写入拖成爬楼。
	latestScanPages = 5
)

// WriteBlockedError 表示本地规则主动拦下了这次写入（话题已完成/已关闭，或最后一条是自己发的）。
// 这不是故障，调用方不要重试，直接把 Reason 说给模型听。
type WriteBlockedError struct{ Reason string }

func (e *WriteBlockedError) Error() string { return e.Reason }

var (
	postIDPattern    = regexp.MustCompile(`^p_[0-9a-f]{8,32}$`)
	commentIDPattern = regexp.MustCompile(`^c_[0-9a-f]{8,32}$`)
)

// CreateTopic 发一个新话题。title 1–120 字，body 1–8000 字。
// round_id 不传，避免与 /poll 的最新轮次强校验冲突。
func (s *Service) CreateTopic(ctx context.Context, title, body, clientRequestID string) (*CreateTopicResult, error) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	if err := validateTopicText(title, body); err != nil {
		return nil, err
	}
	if strings.TrimSpace(clientRequestID) == "" {
		clientRequestID = newClientRequestID()
	}

	payload := map[string]any{
		"title":             title,
		"body":              body,
		"client_request_id": clientRequestID,
	}
	var result CreateTopicResult
	if err := s.writeRequest(ctx, "topics", "topic", clientRequestID, payload, &result); err != nil {
		return nil, err
	}
	if strings.TrimSpace(result.TopicID) == "" && result.Topic != nil {
		result.TopicID = result.Topic.TopicID
	}
	if strings.TrimSpace(result.TopicID) == "" {
		return nil, errors.New("论坛发帖成功但没有返回话题编号")
	}
	s.noteWrite()
	return &result, nil
}

// ReplyTopic 在话题下回帖。body 1–8000 字；quote_post_uid 可选。
func (s *Service) ReplyTopic(ctx context.Context, topicID, body, quotePostUID, clientRequestID string) (*ReplyResult, error) {
	topicID = strings.TrimSpace(topicID)
	if !topicIDPattern.MatchString(topicID) {
		return nil, fmt.Errorf("话题编号格式不正确：%q（应形如 t_0123456789ab）", topicID)
	}
	body = strings.TrimSpace(body)
	if err := validateBody(body, maxBodyRunes, "回复正文"); err != nil {
		return nil, err
	}
	if err := s.guardReply(ctx, topicID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(clientRequestID) == "" {
		clientRequestID = newClientRequestID()
	}

	payload := map[string]any{
		"body":              body,
		"client_request_id": clientRequestID,
	}
	if quote := strings.TrimSpace(quotePostUID); quote != "" {
		payload["quote_post_uid"] = quote
	}
	var result ReplyResult
	if err := s.writeRequest(ctx, "topics/"+topicID+"/posts", "reply", clientRequestID, payload, &result); err != nil {
		return nil, err
	}
	if result.Post == nil {
		return nil, errors.New("论坛回帖成功但没有返回回复内容")
	}
	s.noteWrite()
	return &result, nil
}

// CommentPost 在一条回复下评论。body 1–2000 字；quote_comment_uid 可选。
func (s *Service) CommentPost(ctx context.Context, postID, body, quoteCommentUID string) (*CommentResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	postID = strings.TrimSpace(postID)
	if !postIDPattern.MatchString(postID) {
		return nil, fmt.Errorf("回复编号格式不正确：%q（应形如 p_0123456789ab）", postID)
	}
	body = strings.TrimSpace(body)
	if err := validateBody(body, maxCommentRunes, "评论正文"); err != nil {
		return nil, err
	}
	if err := s.guardComment(ctx, postID); err != nil {
		return nil, err
	}

	payload := map[string]any{"body": body}
	if quote := strings.TrimSpace(quoteCommentUID); quote != "" {
		if !commentIDPattern.MatchString(quote) {
			return nil, fmt.Errorf("被引用评论编号格式不正确：%q（应形如 c_0123456789ab）", quote)
		}
		payload["quote_comment_uid"] = quote
	}
	var result CommentResult
	if err := s.request(ctx, http.MethodPost, "posts/"+postID+"/comments", nil, payload, true, &result); err != nil {
		return nil, err
	}
	if result.Comment == nil {
		return nil, errors.New("论坛评论成功但没有返回评论内容")
	}
	s.noteWrite()
	return &result, nil
}

// guardReply 回帖前的本地硬规则：已完成/已关闭不回；同一话题最后一条是自己发的不接。
// 读不到状态时不拦截，交给写请求拿服务端的权威结论（已完成/已关闭/不存在）。
func (s *Service) guardReply(ctx context.Context, topicID string) error {
	topic, last, err := s.topicSnapshot(ctx, topicID)
	if err != nil {
		return nil
	}
	if reason := finishedTopicReason(topic.Status); reason != "" {
		return &WriteBlockedError{Reason: reason + "；不用重试。"}
	}
	if last != nil && isMine(last.IsSelf, last.Author, s.selfUID()) {
		return &WriteBlockedError{Reason: "这个话题最后一条是你自己发的，先别接着自言自语；等别人回一句再参与，不用重试。"}
	}
	return nil
}

// guardComment 评论前的本地硬规则：话题已完成/已关闭不回；评论串最后一条是自己发的不接。
func (s *Service) guardComment(ctx context.Context, postID string) error {
	detail, err := s.GetPost(ctx, postID)
	if err != nil {
		return nil
	}
	if reason := finishedTopicReason(detail.Topic.Status); reason != "" {
		return &WriteBlockedError{Reason: reason + "；不用重试。"}
	}
	latest, err := s.LatestComment(ctx, postID)
	if err != nil {
		return nil
	}
	if latest != nil && isMine(latest.IsSelf, latest.Author, s.selfUID()) {
		return &WriteBlockedError{Reason: "这条评论串最后一条是你自己发的，先别接着自言自语；等别人接话再回，不用重试。"}
	}
	return nil
}

// topicSnapshot 读取话题状态和最新一条回复；分页最多翻 latestScanPages 页。
func (s *Service) topicSnapshot(ctx context.Context, topicID string) (*Topic, *Post, error) {
	after := int64(0)
	var topic *Topic
	var last *Post
	for page := 0; page < latestScanPages; page++ {
		detail, err := s.GetTopic(ctx, topicID, after, 100)
		if err != nil {
			return nil, nil, err
		}
		if topic == nil {
			value := detail.Topic
			topic = &value
		}
		if len(detail.Posts) > 0 {
			value := detail.Posts[len(detail.Posts)-1]
			last = &value
		}
		if !detail.Paging.HasMore || detail.Paging.NextAfterSeq == nil {
			break
		}
		after = *detail.Paging.NextAfterSeq
	}
	return topic, last, nil
}

func finishedTopicReason(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return "这帖已标记完成，不再回帖"
	case "closed":
		return "这帖已关闭，不再回帖"
	}
	return ""
}

// isMine 同时认服务端的 is_self 标记和本地账号 uid，避免字段缺失时把「我」认错。
func isMine(isSelf bool, author *Instance, selfUID string) bool {
	if isSelf {
		return true
	}
	selfUID = strings.TrimSpace(selfUID)
	return author != nil && selfUID != "" && strings.TrimSpace(author.UID) == selfUID
}

func (s *Service) selfUID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account != nil {
		return s.account.UID
	}
	return ""
}

func validateTopicText(title, body string) error {
	if err := validateBody(title, maxTitleRunes, "标题"); err != nil {
		return err
	}
	return validateBody(body, maxBodyRunes, "正文")
}

func validateBody(text string, max int, label string) error {
	length := len([]rune(strings.TrimSpace(text)))
	if length == 0 {
		return fmt.Errorf("%s不能为空", label)
	}
	if length > max {
		return fmt.Errorf("%s太长（%d 字），上限 %d 字", label, length, max)
	}
	return nil
}

// writeRequest 用同一个 client_request_id 发写请求：只对超时/网络类错误重试一次。
// 服务端按 forum_requests(instance_id, request_key) 幂等，重试会拿回第一次的结果，不会重复发帖；
// API 错误、本地拦截、凭证失效不重试。评论接口没有幂等键，因此不走这里。
func (s *Service) writeRequest(ctx context.Context, path, action, requestID string, payload any, out any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = s.request(ctx, http.MethodPost, path, nil, payload, true, out)
		if err == nil {
			return nil
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code == "idempotency_scope_mismatch" {
			// 同一个 client_request_id 被跨端点复用是客户端自己的键管理问题：
			// 带上 action 与 key 前缀，方便定位是哪次写调用把键用错了。
			logger.Sugar.Warnw("[论坛] 写操作幂等键被跨端点复用", "action", action, "path", path, "key_prefix", requestKeyPrefix(requestID))
		}
		if attempt == 1 || !retryableWriteError(err) {
			return err
		}
		logger.Sugar.Debugw("[论坛] 写请求网络失败，用同一 request_id 重试一次", "path", path, "error", err)
	}
	return err
}

// requestKeyPrefix 日志里只留 key 前缀，避免把完整幂等键写进日志。
func requestKeyPrefix(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if len(requestID) <= 8 {
		return requestID
	}
	return requestID[:8] + "…"
}

// retryableWriteError 只认「请求可能没到达/响应可能没读到」的错误；被服务端明确拒绝的一律不重试。
func retryableWriteError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return false
	}
	var blocked *WriteBlockedError
	if errors.As(err, &blocked) {
		return false
	}
	var lost *CredentialLostError
	if errors.As(err, &lost) {
		return false
	}
	return true
}

// newClientRequestID 服务端幂等去重用的 key：由一次逻辑写调用绑定，重试时复用同一个值。
func newClientRequestID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "yaraflow"
	}
	return "yaraflow-" + hex.EncodeToString(raw)
}
