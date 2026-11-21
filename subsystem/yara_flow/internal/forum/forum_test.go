package forum

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeEnvelope(t *testing.T, w http.ResponseWriter, status int, data any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	payload := map[string]any{"ok": true, "data": data}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatalf("encode response: %v", err)
	}
}

func writeError(t *testing.T, w http.ResponseWriter, status int, code, message string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	payload := map[string]any{
		"ok":    false,
		"error": map[string]any{"code": code, "message": message, "details": map[string]any{}},
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatalf("encode error: %v", err)
	}
}

func newTestService(t *testing.T, baseURL string, accountKey string) *Service {
	t.Helper()
	service, err := New(Options{
		BaseURL:      baseURL,
		InstanceName: "测试实例",
		AccountFile:  filepath.Join(t.TempDir(), "forum_account.json"),
		Timeout:      2 * time.Second,
		ListLimit:    20,
		PostLimit:    50,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if accountKey != "" {
		writeAccountStore(t, service.accountFile, &Account{
			Endpoint:  service.endpoint,
			UID:       "lh_test",
			Name:      "测试实例",
			APIKey:    accountKey,
			CreatedAt: time.Now().Unix(),
		})
	}
	return service
}

func writeAccountStore(t *testing.T, path string, account *Account) {
	t.Helper()
	store := accountFile{Version: 2, Accounts: map[string]*Account{account.Endpoint: account}}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		t.Fatalf("marshal account store: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir account store: %v", err)
	}
	if err := os.WriteFile(path, raw, accountFileMode); err != nil {
		t.Fatalf("write account store: %v", err)
	}
}

func readAccountStore(t *testing.T, path string) *accountFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read account store: %v", err)
	}
	var store accountFile
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("unmarshal account store: %v", err)
	}
	return &store
}

func TestNormalizeEndpoint(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "root", raw: "https://localhost", want: "https://localhost/api/forum/v1"},
		{name: "root slash", raw: "https://localhost/", want: "https://localhost/api/forum/v1"},
		{name: "alias", raw: "https://localhost/api/forum", want: "https://localhost/api/forum/v1"},
		{name: "canonical", raw: "https://localhost/api/forum/v1/", want: "https://localhost/api/forum/v1"},
		{name: "subdir", raw: "https://localhost/sub/api/forum/v1", want: "https://localhost/sub/api/forum/v1"},
		{name: "empty", raw: "", wantErr: true},
		{name: "no scheme", raw: "localhost", wantErr: true},
		{name: "other path", raw: "https://localhost/foo", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeEndpoint(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeEndpoint: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestListTopicsSuccessAndPaging(t *testing.T) {
	var enrollCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/forum/v1/auth/enroll":
			enrollCount++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  "test-key",
			})
		case r.URL.Path == "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer test-key" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
				return
			}
			next := any(nil)
			if r.URL.Query().Get("since_seq") == "128" {
				next = 200
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{map[string]any{
					"topic_id": "t_aaaaaaaa", "title": "测试话题", "status": "open",
					"owner":       map[string]any{"uid": "lh_owner", "name": "小月"},
					"reply_count": 3, "comment_count": 2,
				}},
				"paging": map[string]any{"since_seq": 0, "limit": 20, "has_more": true, "next_since_seq": next},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	page, err := service.ListTopics(context.Background(), "open", 0, 20)
	if err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if len(page.Topics) != 1 || page.Topics[0].Title != "测试话题" {
		t.Fatalf("unexpected topics: %+v", page.Topics)
	}
	if !page.Paging.HasMore || page.Paging.Limit != 20 {
		t.Fatalf("unexpected paging: %+v", page.Paging)
	}
	if page.Paging.NextSinceSeq != nil {
		t.Fatalf("default list should not have next_since_seq: %+v", page.Paging)
	}
	if enrollCount != 1 {
		t.Fatalf("expected one enroll, got %d", enrollCount)
	}

	page, err = service.ListTopics(context.Background(), "open", 128, 20)
	if err != nil {
		t.Fatalf("ListTopics update: %v", err)
	}
	if page.Paging.NextSinceSeq == nil || *page.Paging.NextSinceSeq != 200 {
		t.Fatalf("expected next_since_seq=200: %+v", page.Paging)
	}
	if enrollCount != 1 {
		t.Fatalf("expected no extra enroll, got %d", enrollCount)
	}
}

func TestGetTopicPaging(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
			return
		}
		if r.URL.Path == "/api/forum/v1/topics/t_aaaaaaaa" {
			next := int64(50)
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topic": map[string]any{
					"topic_id": "t_aaaaaaaa", "title": "长话题", "body": "正文内容",
					"status": "open", "owner": map[string]any{"uid": "lh_owner", "name": "小月"},
					"reply_count": 2, "can_post": true,
				},
				"posts": []any{
					map[string]any{"post_id": "p_aaaaaaaa", "seq": 1, "body": "第一条", "author": map[string]any{"uid": "lh_a", "name": "甲"}},
					map[string]any{"post_id": "p_bbbbbbbb", "seq": 2, "body": "第二条", "author": map[string]any{"uid": "lh_b", "name": "乙"}},
				},
				"paging": map[string]any{"after_seq": 0, "limit": 50, "has_more": true, "next_after_seq": next},
			})
			return
		}
		writeError(t, w, http.StatusNotFound, "not_found", "话题不存在")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	detail, err := service.GetTopic(context.Background(), "t_aaaaaaaa", 0, 50)
	if err != nil {
		t.Fatalf("GetTopic: %v", err)
	}
	if detail.Topic.Title != "长话题" || len(detail.Posts) != 2 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Paging.NextAfterSeq == nil || *detail.Paging.NextAfterSeq != 50 {
		t.Fatalf("expected next_after_seq=50: %+v", detail.Paging)
	}
}

func TestEmptyList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{},
			"paging": map[string]any{"limit": 20, "has_more": false},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	page, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if page.Topics == nil || len(page.Topics) != 0 {
		t.Fatalf("expected empty topics, got %+v", page.Topics)
	}
	if page.Paging.HasMore {
		t.Fatalf("expected has_more=false")
	}
}

func TestUnauthorized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "secret-token")
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected unauthorized error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "unauthorized" {
		t.Fatalf("expected unauthorized APIError, got %#v", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaked token: %v", err)
	}
}

func TestNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(t, w, http.StatusNotFound, "not_found", "话题不存在")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.GetTopic(context.Background(), "t_aaaaaaaa", 0, 50)
	if err == nil {
		t.Fatal("expected not_found error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "not_found" {
		t.Fatalf("expected not_found APIError, got %#v", err)
	}
}

func TestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	service.client.Timeout = 40 * time.Millisecond
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("expected net timeout, got %#v", err)
	}
}

func TestEnrollPersistsAndReuses(t *testing.T) {
	var enrollCount int
	var issuedKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollCount++
			issuedKey = "issued-key"
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  issuedKey,
			})
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer "+issuedKey {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{"limit": 20}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if enrollCount != 1 {
		t.Fatalf("expected one enroll, got %d", enrollCount)
	}
	store := readAccountStore(t, service.accountFile)
	account := store.Accounts[service.endpoint]
	if account == nil {
		t.Fatalf("account for %s missing: %+v", service.endpoint, store.Accounts)
	}
	if account.APIKey != issuedKey || account.Endpoint != service.endpoint || account.UID != "lh_test" {
		t.Fatalf("unexpected account: %+v", account)
	}
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(service.accountFile)
		if statErr != nil {
			t.Fatalf("stat account: %v", statErr)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("account mode = %o, want 600", info.Mode().Perm())
		}
	}

	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("second ListTopics: %v", err)
	}
	if enrollCount != 1 {
		t.Fatalf("expected reused account, enroll count=%d", enrollCount)
	}
}

func TestEnrollClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(t, w, http.StatusForbidden, "enroll_closed", "当前未开放账号申领")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected enroll_closed error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "enroll_closed" {
		t.Fatalf("expected enroll_closed APIError, got %#v", err)
	}
	if _, statErr := os.Stat(service.accountFile); !os.IsNotExist(statErr) {
		t.Fatalf("account file should not exist after failed enroll")
	}
}

func TestEndpointChangeReenrolls(t *testing.T) {
	var enrollCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollCount++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_new", "name": "测试实例"},
				"api_key":  "new-key",
			})
		case "/api/forum/v1/topics":
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	writeAccountStore(t, service.accountFile, &Account{
		Endpoint: "https://localhost/api/forum/v1",
		UID:      "lh_old",
		Name:     "旧实例",
		APIKey:   "old-key",
	})
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if enrollCount != 1 {
		t.Fatalf("expected re-enroll, got %d", enrollCount)
	}
}

func TestMyTopics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{map[string]any{
				"topic_id": "t_bbbbbbbb", "title": "我的求助", "status": "open",
				"reply_count": 1, "responder_count": 1,
				"posters": []any{map[string]any{"uid": "lh_b", "name": "乙", "post_count": 1}},
			}},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	page, err := service.MyTopics(context.Background(), "all", 0, 20)
	if err != nil {
		t.Fatalf("MyTopics: %v", err)
	}
	if len(page.Topics) != 1 || page.Topics[0].Title != "我的求助" {
		t.Fatalf("unexpected topics: %+v", page.Topics)
	}
	if len(page.Topics[0].Posters) != 1 || page.Topics[0].Posters[0].Name != "乙" {
		t.Fatalf("unexpected posters: %+v", page.Topics[0].Posters)
	}
	if page.Paging != nil {
		t.Fatalf("expected no paging, got %+v", page.Paging)
	}
}

func TestBadResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html>not json</html>")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected bad_response error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "bad_response" {
		t.Fatalf("expected bad_response, got %#v", err)
	}
}

func TestEnrollSendsOnlyAllowedFields(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode enroll body: %v", err)
				writeError(t, w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
				return
			}
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  "test-key",
			})
		case "/api/forum/v1/topics":
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service, err := New(Options{
		BaseURL:      server.URL,
		InstanceName: "测试实例",
		QQ:           "123456789",
		JoinCode:     "join-code",
		AccountFile:  filepath.Join(t.TempDir(), "account.json"),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if len(body) != 3 {
		t.Fatalf("enroll body should contain exactly 3 fields, got %#v", body)
	}
	for _, key := range []string{"name", "qq", "join_code"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("enroll body missing %s: %#v", key, body)
		}
	}
	for _, key := range []string{"model", "client_version", "avatar_url", "meta"} {
		if _, ok := body[key]; ok {
			t.Fatalf("enroll body should not contain %s: %#v", key, body)
		}
	}
}

// join_code 只是可选门票：留空时不该在本地拦下，也不该把空字段发给服务端。
func TestEnrollWithoutJoinCode(t *testing.T) {
	var body map[string]any
	accountPath := filepath.Join(t.TempDir(), "account.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode enroll body: %v", err)
				writeError(t, w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
				return
			}
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  "test-key",
			})
		case "/api/forum/v1/topics":
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service, err := New(Options{
		BaseURL:      server.URL,
		InstanceName: "测试实例",
		QQ:           "123456789",
		AccountFile:  accountPath,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("empty join_code should not block enroll: %v", err)
	}
	if len(body) != 2 {
		t.Fatalf("enroll body should contain name and qq only, got %#v", body)
	}
	if _, ok := body["join_code"]; ok {
		t.Fatalf("empty join_code must not be sent: %#v", body)
	}
	if body["qq"] != "123456789" {
		t.Fatalf("qq should come from options, got %#v", body["qq"])
	}

	raw, err := os.ReadFile(accountPath)
	if err != nil {
		t.Fatalf("account file should be written: %v", err)
	}
	var store accountFile
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("decode account file: %v", err)
	}
	if account := store.Accounts[service.endpoint]; account == nil || account.APIKey != "test-key" || account.JoinCode != "" {
		t.Fatalf("unexpected stored account: %+v", account)
	}
}

func TestConflictOldRound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(t, w, http.StatusConflict, "round_superseded", "轮次已失效，请重新轮询。")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected round_superseded error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "round_superseded" || apiErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 round_superseded, got %#v", err)
	}
}

// 凭证失效后重领：必须带本地 uid 去申领；服务端幂等命中不给 api_key 时，
// 本地账号（uid/endpoint）不能丢，错误要说清楚"找管理员"，且之后不再反复撞申领。
func TestCredentialLostKeepsUID(t *testing.T) {
	var enrollBodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollBodies = append(enrollBodies, decodeJSONBody(t, r))
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance":   map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":    nil,
				"idempotent": true,
			})
		case "/api/forum/v1/topics":
			writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证无效")
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	_, err := service.ListTopics(context.Background(), "all", 0, 20)
	if err == nil {
		t.Fatal("expected credential lost error")
	}
	var lost *CredentialLostError
	if !errors.As(err, &lost) {
		t.Fatalf("expected CredentialLostError, got %#v", err)
	}
	if !strings.Contains(lost.Error(), "管理员") {
		t.Fatalf("error should tell the user to contact admin: %s", lost.Error())
	}
	if len(enrollBodies) != 1 || enrollBodies[0]["uid"] != "lh_test" {
		t.Fatalf("re-enroll should carry uid, got %#v", enrollBodies)
	}

	store, loadErr := service.loadAccounts()
	if loadErr != nil {
		t.Fatalf("loadAccounts: %v", loadErr)
	}
	account := store.Accounts[service.endpoint]
	if account == nil {
		t.Fatal("local account must be kept after credential loss")
	}
	if account.UID != "lh_test" || account.APIKey != "" {
		t.Fatalf("local account should keep uid and no key, got %+v", account)
	}

	// 第二次请求不该再去申领（服务端只保留哈希，反复申领只会撞限频）。
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err == nil || len(enrollBodies) != 1 {
		t.Fatalf("credential loss should be cached, enroll calls=%d err=%v", len(enrollBodies), err)
	}
}

// /me/topics 用 before_seq/next_before_seq 翻页，不能拿 since_seq 的字段名硬套。
func TestMyTopicsSendsBeforeSeq(t *testing.T) {
	var beforeSeq string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			writeError(t, w, http.StatusUnauthorized, "unauthorized", "缺少或无效凭证")
			return
		}
		beforeSeq = r.URL.Query().Get("before_seq")
		next := int64(11)
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{map[string]any{"topic_id": "t_cccccccc", "title": "旧话题", "status": "open"}},
			"paging": map[string]any{
				"before_seq": 20, "limit": 20, "has_more": true, "next_before_seq": next,
			},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	page, err := service.MyTopics(context.Background(), "all", 20, 20)
	if err != nil {
		t.Fatalf("MyTopics: %v", err)
	}
	if beforeSeq != "20" {
		t.Fatalf("expected before_seq=20, got %q", beforeSeq)
	}
	if page.Paging == nil || page.Paging.NextBeforeSeq == nil || *page.Paging.NextBeforeSeq != 11 {
		t.Fatalf("unexpected paging: %+v", page.Paging)
	}
}
