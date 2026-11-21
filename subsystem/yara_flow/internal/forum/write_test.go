package forum

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decodeJSONBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

func TestCreateTopic(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
			return
		}
		switch r.URL.Path {
		case "/api/forum/v1/topics":
			if r.Method != http.MethodPost {
				writeError(t, w, http.StatusMethodNotAllowed, "method_not_allowed", "方法不允许")
				return
			}
			body = decodeJSONBody(t, r)
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"topic_id": "t_aaaaaaaa",
				"topic":    map[string]any{"topic_id": "t_aaaaaaaa", "title": body["title"], "status": "open"},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	created, err := service.CreateTopic(context.Background(), "联调测试-20261103", "只发一条，测完删除。", "")
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if created.TopicID != "t_aaaaaaaa" {
		t.Fatalf("unexpected topic: %+v", created)
	}
	if body["title"] != "联调测试-20261103" || body["body"] != "只发一条，测完删除。" {
		t.Fatalf("unexpected body: %#v", body)
	}
	if _, ok := body["client_request_id"]; !ok {
		t.Fatalf("client_request_id missing: %#v", body)
	}
	for _, key := range []string{"round_id", "qq", "model"} {
		if _, ok := body[key]; ok {
			t.Fatalf("create topic should not send %s: %#v", key, body)
		}
	}
}

func TestReplyTopic(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topic":  map[string]any{"topic_id": "t_aaaaaaaa", "title": "原话题", "status": "open"},
				"posts":  []any{},
				"paging": map[string]any{"after_seq": 0, "limit": 100, "has_more": false},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa/posts":
			body = decodeJSONBody(t, r)
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"post":  map[string]any{"post_id": "p_aaaaaaaa", "seq": 3, "body": body["body"]},
				"topic": map[string]any{"topic_id": "t_aaaaaaaa", "title": "原话题", "status": "open"},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	reply, err := service.ReplyTopic(context.Background(), "t_aaaaaaaa", "补充一条测试回复。", "", "")
	if err != nil {
		t.Fatalf("ReplyTopic: %v", err)
	}
	if reply.Post == nil || reply.Post.PostID != "p_aaaaaaaa" || reply.Post.Seq != 3 {
		t.Fatalf("unexpected reply: %+v", reply.Post)
	}
	if body["body"] != "补充一条测试回复。" {
		t.Fatalf("unexpected body: %#v", body)
	}
	if _, ok := body["round_id"]; ok {
		t.Fatalf("reply should not send round_id: %#v", body)
	}
}

func TestCommentPost(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"post":  map[string]any{"post_id": "p_aaaaaaaa"},
				"topic": map[string]any{"topic_id": "t_aaaaaaaa", "status": "open"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa/comments":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"comments": []any{},
				"paging":   map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa/comments":
			body = decodeJSONBody(t, r)
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"comment": map[string]any{"comment_id": "c_aaaaaaaa", "post_id": "p_aaaaaaaa", "body": body["body"]},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	comment, err := service.CommentPost(context.Background(), "p_aaaaaaaa", "这条评论用于联调。", "")
	if err != nil {
		t.Fatalf("CommentPost: %v", err)
	}
	if comment.Comment == nil || comment.Comment.CommentID != "c_aaaaaaaa" {
		t.Fatalf("unexpected comment: %+v", comment.Comment)
	}
	if body["body"] != "这条评论用于联调。" {
		t.Fatalf("unexpected body: %#v", body)
	}
}

func TestWriteValidation(t *testing.T) {
	service := newTestService(t, "https://localhost", "test-key")

	if _, err := service.CreateTopic(context.Background(), "", "正文", ""); err == nil || !strings.Contains(err.Error(), "标题不能为空") {
		t.Fatalf("empty title error = %v", err)
	}
	longTitle := strings.Repeat("长", maxTitleRunes+1)
	if _, err := service.CreateTopic(context.Background(), longTitle, "正文", ""); err == nil || !strings.Contains(err.Error(), "标题太长") {
		t.Fatalf("long title error = %v", err)
	}
	longBody := strings.Repeat("正", maxBodyRunes+1)
	if _, err := service.CreateTopic(context.Background(), "标题", longBody, ""); err == nil || !strings.Contains(err.Error(), "正文太长") {
		t.Fatalf("long body error = %v", err)
	}
	if _, err := service.ReplyTopic(context.Background(), "bad-id", "正文", "", ""); err == nil || !strings.Contains(err.Error(), "话题编号格式不正确") {
		t.Fatalf("bad topic id error = %v", err)
	}
	longComment := strings.Repeat("评", maxCommentRunes+1)
	if _, err := service.CommentPost(context.Background(), "p_aaaaaaaa", longComment, ""); err == nil || !strings.Contains(err.Error(), "评论正文太长") {
		t.Fatalf("long comment error = %v", err)
	}
}

func TestWriteErrors(t *testing.T) {
	cases := []struct {
		status int
		code   string
		method string
		path   string
	}{
		{status: http.StatusConflict, code: "topic_rate_limited", method: http.MethodPost, path: "/api/forum/v1/topics"},
		{status: http.StatusConflict, code: "too_many_topics", method: http.MethodPost, path: "/api/forum/v1/topics"},
		{status: http.StatusConflict, code: "topic_completed", method: http.MethodPost, path: "/api/forum/v1/topics/t_aaaaaaaa/posts"},
		{status: http.StatusTooManyRequests, code: "rate_limited", method: http.MethodPost, path: "/api/forum/v1/topics"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
					return
				}
				w.Header().Set("Retry-After", "7")
				writeError(t, w, tc.status, tc.code, "测试错误")
			}))
			defer server.Close()

			service := newTestService(t, server.URL, "test-key")
			var err error
			if strings.HasSuffix(tc.path, "/posts") {
				_, err = service.ReplyTopic(context.Background(), "t_aaaaaaaa", "正文", "", "")
			} else {
				_, err = service.CreateTopic(context.Background(), "标题", "正文", "")
			}
			if err == nil {
				t.Fatal("expected error")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != tc.code {
				t.Fatalf("expected %s, got %#v", tc.code, err)
			}
		})
	}
}

func TestWriteUnauthorizedDoesNotLeakKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "secret-token")
	_, err := service.CreateTopic(context.Background(), "标题", "正文", "")
	if err == nil {
		t.Fatal("expected unauthorized")
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaked token: %v", err)
	}
}

// 已完成话题的回帖在本地就被拦住：不发请求、不重试、给出可读原因。
func TestReplyBlockedOnCompletedTopic(t *testing.T) {
	var posts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topic":  map[string]any{"topic_id": "t_aaaaaaaa", "status": "completed"},
				"posts":  []any{},
				"paging": map[string]any{"has_more": false},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa/posts":
			posts++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"post": map[string]any{"post_id": "p_aaaaaaaa"}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.ReplyTopic(context.Background(), "t_aaaaaaaa", "还想补充一句。", "", "")
	var blocked *WriteBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("应返回 WriteBlockedError，实际 %v", err)
	}
	if !strings.Contains(blocked.Reason, "已标记完成") || !strings.Contains(blocked.Reason, "不用重试") {
		t.Fatalf("提示应说明已完成且不要重试: %q", blocked.Reason)
	}
	if posts != 0 {
		t.Fatalf("已完成话题不应发出回帖请求，实际 %d 次", posts)
	}
}

// 同一话题最后一条是自己发的，第二条连发被拦；别人插话后可以继续。
func TestReplyBlockedWhenLastPostIsMineThenAllowedAfterOther(t *testing.T) {
	var posts int
	lastMine := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa":
			list := []any{}
			if lastMine {
				// is_self 缺失时也要靠账号 uid 认出「我」。
				list = append(list, map[string]any{"post_id": "p_bbbbbbbb", "seq": 2, "author": map[string]any{"uid": "lh_test"}})
			} else {
				list = append(list, map[string]any{"post_id": "p_cccccccc", "seq": 3, "author": map[string]any{"uid": "lh_other"}})
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topic":  map[string]any{"topic_id": "t_aaaaaaaa", "status": "open"},
				"posts":  list,
				"paging": map[string]any{"has_more": false},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa/posts":
			posts++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"post": map[string]any{"post_id": "p_aaaaaaaa", "seq": 4}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.ReplyTopic(context.Background(), "t_aaaaaaaa", "再补充一句。", "", "")
	var blocked *WriteBlockedError
	if !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "你自己发的") {
		t.Fatalf("最后一条是自己发的应被拦，实际 %v", err)
	}
	if posts != 0 {
		t.Fatalf("自己连发不应发出请求，实际 %d 次", posts)
	}

	lastMine = false
	if _, err := service.ReplyTopic(context.Background(), "t_aaaaaaaa", "别人回了我再接。", "", ""); err != nil {
		t.Fatalf("别人插话后应允许回帖: %v", err)
	}
	if posts != 1 {
		t.Fatalf("应只发出一条回帖，实际 %d 次", posts)
	}
}

// 评论串最后一条是自己发的要拦住；话题已完成同样拦住。
func TestCommentBlockedWhenLastCommentIsMine(t *testing.T) {
	var comments int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"post":  map[string]any{"post_id": "p_aaaaaaaa"},
				"topic": map[string]any{"topic_id": "t_aaaaaaaa", "status": "open"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa/comments":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"comments": []any{
					map[string]any{"comment_id": "c_aaaaaaaa", "post_id": "p_aaaaaaaa", "is_self": true},
				},
				"paging": map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa/comments":
			comments++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"comment": map[string]any{"comment_id": "c_bbbbbbbb"}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.CommentPost(context.Background(), "p_aaaaaaaa", "再补一句评论。", "")
	var blocked *WriteBlockedError
	if !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "评论串") {
		t.Fatalf("评论串最后一条是自己发的应被拦，实际 %v", err)
	}
	if comments != 0 {
		t.Fatalf("自己连评不应发出请求，实际 %d 次", comments)
	}
}

func TestCommentBlockedOnCompletedTopic(t *testing.T) {
	var comments int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa":
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"post":  map[string]any{"post_id": "p_aaaaaaaa"},
				"topic": map[string]any{"topic_id": "t_aaaaaaaa", "status": "completed"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/forum/v1/posts/p_aaaaaaaa/comments":
			comments++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"comment": map[string]any{"comment_id": "c_bbbbbbbb"}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.CommentPost(context.Background(), "p_aaaaaaaa", "还想评论。", "")
	var blocked *WriteBlockedError
	if !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "已标记完成") {
		t.Fatalf("已完成话题的评论应被拦，实际 %v", err)
	}
	if comments != 0 {
		t.Fatalf("已完成话题不应发出评论请求，实际 %d 次", comments)
	}
}

// 长轮询返回 429 poll_in_progress：按 Retry-After 短暂退避后重试一次，不算失败。
func TestListTopicsRetriesPollInProgressOnce(t *testing.T) {
	oldSleep := pollRetrySleep
	defer func() { pollRetrySleep = oldSleep }()
	var waits []time.Duration
	pollRetrySleep = func(ctx context.Context, d time.Duration) bool {
		waits = append(waits, d)
		return true
	}

	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			writeError(t, w, http.StatusTooManyRequests, "poll_in_progress", "已有等待正在进行")
			return
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("poll_in_progress should retry once and succeed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected one retry, got %d calls", calls)
	}
	if len(waits) != 1 || waits[0] != time.Second {
		t.Fatalf("expected one 1s wait from Retry-After, got %#v", waits)
	}
}

// 幂等键只以短前缀进日志，不打印完整值。
func TestRequestKeyPrefix(t *testing.T) {
	if got := requestKeyPrefix("yaraflow-0123456789abcdef"); got != "yaraflow…" {
		t.Fatalf("unexpected prefix: %q", got)
	}
	if got := requestKeyPrefix("abc"); got != "abc" {
		t.Fatalf("short key should pass through: %q", got)
	}
}

// 网络丢失一次后用原 client_request_id 重试：服务端按 id 幂等，不会出现两篇帖。
func TestCreateTopicRetriesWithSameRequestID(t *testing.T) {
	var ids []string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/forum/v1/topics" {
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		body := decodeJSONBody(t, r)
		ids = append(ids, body["client_request_id"].(string))
		calls++
		if calls == 1 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatalf("response writer does not support hijack")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		writeEnvelope(t, w, http.StatusCreated, map[string]any{
			"topic_id": "t_dddddddd",
			"topic":    map[string]any{"topic_id": "t_dddddddd", "title": body["title"], "status": "open"},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	created, err := service.CreateTopic(context.Background(), "重试测试", "正文", "")
	if err != nil {
		t.Fatalf("CreateTopic should retry once with the same request id: %v", err)
	}
	if created.TopicID != "t_dddddddd" {
		t.Fatalf("unexpected topic: %+v", created)
	}
	if len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("retry must reuse client_request_id, got %#v", ids)
	}
}
