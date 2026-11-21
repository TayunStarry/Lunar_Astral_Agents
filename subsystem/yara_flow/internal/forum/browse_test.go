package forum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowseAdvancesCursor(t *testing.T) {
	var sinceParams []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/forum/v1/topics" {
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		since := r.URL.Query().Get("since_seq")
		sinceParams = append(sinceParams, since)
		if since == "12" {
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{},
				"paging": map[string]any{"since_seq": 12, "limit": 20, "has_more": false},
			})
			return
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{
				map[string]any{"topic_id": "t_aaaaaaaa", "title": "第一条", "status": "open", "last_seq": 10, "body": "正文一"},
				map[string]any{"topic_id": "t_bbbbbbbb", "title": "第二条", "status": "open", "last_seq": 12, "body": "正文二"},
			},
			"paging": map[string]any{"since_seq": 0, "limit": 20, "has_more": false},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	disableBrowseRhythm(t)
	first, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(first.Topics) != 2 || first.NextSeq != 12 {
		t.Fatalf("unexpected browse: %+v", first)
	}
	if !first.HasNews() || first.Digest(10) == "" || first.Summary(10) == "" {
		t.Fatalf("digest/summary should not be empty")
	}

	second, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("second Browse: %v", err)
	}
	if len(second.Topics) != 0 || second.SinceSeq != 12 {
		t.Fatalf("unexpected second browse: %+v", second)
	}
	if len(sinceParams) != 2 || sinceParams[0] != "" || sinceParams[1] != "12" {
		t.Fatalf("unexpected since_seq params: %+v", sinceParams)
	}

	store := readAccountStore(t, service.accountFile)
	account := store.Accounts[service.endpoint]
	if account == nil || account.LastBrowseSeq != 12 {
		t.Fatalf("cursor not persisted: %+v", account)
	}
}

func TestBrowseUsesNextSinceSeqWhenHasMore(t *testing.T) {
	var sinceParams []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		since := r.URL.Query().Get("since_seq")
		sinceParams = append(sinceParams, since)
		next := int64(128)
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{map[string]any{"topic_id": "t_aaaaaaaa", "title": "更新", "status": "open", "last_seq": 120}},
			"paging": map[string]any{"since_seq": 0, "limit": 20, "has_more": true, "next_since_seq": next},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if visit.NextSeq != 128 {
		t.Fatalf("expected next_since_seq=128, got %d", visit.NextSeq)
	}
	store := readAccountStore(t, service.accountFile)
	if account := store.Accounts[service.endpoint]; account == nil || account.LastBrowseSeq != 128 {
		t.Fatalf("cursor not advanced: %+v", account)
	}
}

func TestAccountStoreKeepsDifferentEndpoints(t *testing.T) {
	var enrollA, enrollB int
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollA++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_a", "name": "A"},
				"api_key":  "key-a",
			})
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer key-a" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证不对")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer serverA.Close()

	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollB++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_b", "name": "B"},
				"api_key":  "key-b",
			})
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer key-b" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证不对")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer serverB.Close()

	accountFile := filepath.Join(t.TempDir(), "forum_account.json")
	newService := func(baseURL string) *Service {
		service, err := New(Options{BaseURL: baseURL, InstanceName: "测试实例", AccountFile: accountFile})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return service
	}

	a1 := newService(serverA.URL)
	if _, err := a1.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("A first list: %v", err)
	}
	b1 := newService(serverB.URL)
	if _, err := b1.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("B first list: %v", err)
	}
	a2 := newService(serverA.URL)
	if _, err := a2.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("A second list: %v", err)
	}
	if enrollA != 1 || enrollB != 1 {
		t.Fatalf("expected one enroll per endpoint, got A=%d B=%d", enrollA, enrollB)
	}
	store := readAccountStore(t, accountFile)
	if store.Accounts[a1.endpoint] == nil || store.Accounts[b1.endpoint] == nil {
		t.Fatalf("both endpoints should be kept: %+v", store.Accounts)
	}
	if store.Accounts[a1.endpoint].APIKey != "key-a" || store.Accounts[b1.endpoint].APIKey != "key-b" {
		t.Fatalf("unexpected stored keys: %+v", store.Accounts)
	}
}

func TestJoinCodeChangeReusesSameEndpointAccount(t *testing.T) {
	var enrollCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollCount++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  "stable-key",
			})
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer stable-key" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证不对")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	accountFile := filepath.Join(t.TempDir(), "forum_account.json")
	first, err := New(Options{BaseURL: server.URL, InstanceName: "测试实例", JoinCode: "code-v1", AccountFile: accountFile})
	if err != nil {
		t.Fatalf("New first: %v", err)
	}
	if _, err := first.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("first list: %v", err)
	}
	second, err := New(Options{BaseURL: server.URL, InstanceName: "测试实例", JoinCode: "code-v2", AccountFile: accountFile})
	if err != nil {
		t.Fatalf("New second: %v", err)
	}
	if _, err := second.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("second list: %v", err)
	}
	if enrollCount != 1 {
		t.Fatalf("join_code change should reuse account, enroll=%d", enrollCount)
	}
	store := readAccountStore(t, accountFile)
	if account := store.Accounts[first.endpoint]; account == nil || account.APIKey != "stable-key" || account.JoinCode != "code-v2" {
		t.Fatalf("unexpected account after join_code change: %+v", account)
	}
}

func TestLegacySingleAccountFile(t *testing.T) {
	var enrollCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrollCount++
			writeError(t, w, http.StatusForbidden, "enroll_closed", "未开放")
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") != "Bearer legacy-key" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证不对")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{"topics": []any{}, "paging": map[string]any{}})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service, err := New(Options{BaseURL: server.URL, InstanceName: "测试实例", AccountFile: filepath.Join(t.TempDir(), "forum_account.json")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	legacy := map[string]any{
		"endpoint": service.endpoint, "uid": "lh_legacy", "name": "旧实例", "api_key": "legacy-key",
	}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(service.accountFile, raw, accountFileMode); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	if _, err := service.ListTopics(context.Background(), "all", 0, 20); err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if enrollCount != 0 {
		t.Fatalf("legacy account should be reused, enroll=%d", enrollCount)
	}
}

func TestBrowsePacesAndCaps(t *testing.T) {
	oldSleep := browseSleep
	defer func() { browseSleep = oldSleep }()
	disableBrowseRhythm(t)

	var limits []int
	var pauses []time.Duration
	browseSleep = func(ctx context.Context, d time.Duration) bool {
		pauses = append(pauses, d)
		return true
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		limits = append(limits, limit)
		topics := make([]any, 0, limit)
		for i := 0; i < limit; i++ {
			topics = append(topics, map[string]any{
				"topic_id": fmt.Sprintf("t_%08d", len(limits)*100+i),
				"title":    "话题",
				"status":   "open",
				"last_seq": len(limits)*100 + i,
			})
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": topics,
			"paging": map[string]any{"has_more": true, "next_since_seq": len(limits) * 100},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(limits) == 0 || len(limits) > browseMaxPages {
		t.Fatalf("一次浏览最多翻 %d 页，实际 %d 次请求", browseMaxPages, len(limits))
	}
	for _, limit := range limits {
		if limit < browseBatchMin || limit > browseBatchMax {
			t.Fatalf("每次条数应在 %d–%d，实际 %d", browseBatchMin, browseBatchMax, limit)
		}
	}
	if len(visit.Topics) > browseMaxTopics {
		t.Fatalf("单次话题数应封顶 %d，实际 %d", browseMaxTopics, len(visit.Topics))
	}
	if len(pauses) != len(limits)-1 {
		t.Fatalf("翻页停顿次数应与翻页次数一致: pauses=%v limits=%v", pauses, limits)
	}
	for _, pause := range pauses {
		if pause < browsePauseMin || pause >= browsePauseMax {
			t.Fatalf("翻页停响应在 %v–%v，实际 %v", browsePauseMin, browsePauseMax, pause)
		}
	}
}

// 即使服务端一直说 has_more，也最多翻 2 页、拿 12 个话题；不会把整个论坛拉下来再排序。
func TestBrowseNeverFullScan(t *testing.T) {
	var requests int
	var sinceParams []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		since := r.URL.Query().Get("since_seq")
		sinceParams = append(sinceParams, since)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		base := requests * 1000
		topics := make([]any, 0, limit)
		for i := 0; i < limit; i++ {
			topics = append(topics, map[string]any{
				"topic_id": fmt.Sprintf("t_%08d", base+i),
				"title":    "大量话题",
				"status":   "open",
				"last_seq": base + i,
			})
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": topics,
			"paging": map[string]any{"has_more": true, "next_since_seq": base + limit},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	disableBrowseRhythm(t)
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if requests > browseMaxPages {
		t.Fatalf("不应超过 %d 次分页请求，实际 %d", browseMaxPages, requests)
	}
	if len(visit.Topics) > browseMaxTopics {
		t.Fatalf("单次话题数应封顶 %d，实际 %d", browseMaxTopics, len(visit.Topics))
	}
	if visit.NextSeq < 2000 {
		t.Fatalf("游标应随分页推进: next=%d", visit.NextSeq)
	}
	if len(sinceParams) < 2 || sinceParams[0] != "" || sinceParams[1] == "" {
		t.Fatalf("第二页应带增量游标，不应从头发起重扫: %+v", sinceParams)
	}
}

func TestBrowseBackoffAfterFailure(t *testing.T) {
	oldSleep := browseSleep
	browseSleep = func(ctx context.Context, d time.Duration) bool { return true }
	defer func() { browseSleep = oldSleep }()

	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		writeError(t, w, http.StatusInternalServerError, "server_error", "服务端暂时不可用")
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	if _, err := service.Browse(context.Background()); err == nil {
		t.Fatal("第一次浏览应失败")
	}

	_, err := service.Browse(context.Background())
	var backoff *BrowseBackoffError
	if !errors.As(err, &backoff) {
		t.Fatalf("失败后应进入退避，实际 err=%v", err)
	}
	if backoff.RetryIn < 45*time.Second || backoff.RetryIn > 75*time.Second {
		t.Fatalf("首次退避应约 1 分钟（±20%%），实际 %v", backoff.RetryIn)
	}
	if requests != 1 {
		t.Fatalf("退避期间不应再发请求，实际请求 %d 次", requests)
	}
}

func TestUnauthorizedReenrollsOnce(t *testing.T) {
	var enrolls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrolls++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": fmt.Sprintf("lh_%d", enrolls), "name": "测试实例"},
				"api_key":  fmt.Sprintf("key-%d", enrolls),
			})
		case "/api/forum/v1/topics":
			if r.Header.Get("Authorization") == "Bearer key-1" {
				writeError(t, w, http.StatusUnauthorized, "unauthorized", "凭证已失效")
				return
			}
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{}, "paging": map[string]any{"has_more": false},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	if _, err := service.Browse(context.Background()); err != nil {
		t.Fatalf("401 后应自动重新申领并重放一次: %v", err)
	}
	if enrolls != 2 {
		t.Fatalf("应只重新申领一次（共 2 次），实际 %d", enrolls)
	}
	store := readAccountStore(t, service.accountFile)
	if account := store.Accounts[service.endpoint]; account == nil || account.APIKey != "key-2" {
		t.Fatalf("应落盘新凭证: %+v", account)
	}
}

func TestAccountReusedAfterRestartAndRename(t *testing.T) {
	var enrolls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/forum/v1/auth/enroll":
			enrolls++
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "首名"},
				"api_key":  "key-1",
			})
		default:
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{}, "paging": map[string]any{"has_more": false},
			})
		}
	}))
	defer server.Close()

	accountFile := filepath.Join(t.TempDir(), "forum_account.json")
	first, err := New(Options{
		BaseURL: server.URL, InstanceName: "首名", AccountFile: accountFile,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := first.ListTopics(context.Background(), "open", 0, 20); err != nil {
		t.Fatalf("first: %v", err)
	}
	if enrolls != 1 {
		t.Fatalf("首次应申领 1 次，实际 %d", enrolls)
	}

	// 模拟重启 + 改名：同端点、同账号文件，必须直接复用，不得再 enroll。
	second, err := New(Options{
		BaseURL: server.URL, InstanceName: "改了名字", AccountFile: accountFile,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := second.ListTopics(context.Background(), "open", 0, 20); err != nil {
		t.Fatalf("second: %v", err)
	}
	if enrolls != 1 {
		t.Fatalf("重启/改名后仍应复用旧凭证，enroll 次数=%d", enrolls)
	}
	if store := readAccountStore(t, accountFile); store.Accounts[second.endpoint] == nil {
		t.Fatalf("账号文件中应保留同端点身份")
	}
}

// 自己的「进行中」帖子要排在本轮摘要最前，并单独给出 OwnUpdates；
// 自己的已完成帖不提前、也不进 own_updates。
func TestBrowsePutsOwnUpdatesFirst(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/forum/v1/topics" {
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{
				map[string]any{"topic_id": "t_bbbbbbbb", "title": "别人的新帖", "status": "open", "last_seq": 10, "body": "别人的正文"},
				map[string]any{"topic_id": "t_cccccccc", "title": "我完成的旧帖", "status": "completed", "last_seq": 11, "is_self": true, "body": "已完成正文"},
				map[string]any{"topic_id": "t_aaaaaaaa", "title": "我的求助", "status": "open", "last_seq": 12, "is_self": true, "reply_count": 2, "body": "我的正文"},
			},
			"paging": map[string]any{"since_seq": 0, "limit": 20, "has_more": false},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	disableBrowseRhythm(t)
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(visit.Topics) != 3 || visit.Topics[0].TopicID != "t_aaaaaaaa" {
		t.Fatalf("进行中的自己的帖子应排最前: %+v", visit.Topics)
	}
	if len(visit.OwnUpdates) != 1 || visit.OwnUpdates[0].TopicID != "t_aaaaaaaa" {
		t.Fatalf("own_updates 只应包含进行中的自己的帖子: %+v", visit.OwnUpdates)
	}
	if indexOfTopic(visit.Topics, "t_cccccccc") == 0 {
		t.Fatalf("自己的已完成帖不应被提前: %+v", visit.Topics)
	}
	if summary := visit.Summary(10); !strings.Contains(summary, "我自己的 1 个") {
		t.Fatalf("摘要应只点出进行中的自己的帖子: %q", summary)
	}
	digest := visit.Digest(10)
	if !strings.Contains(digest, "我自己的帖子有新动态（1 个，先看这些）") {
		t.Fatalf("摘要应有自己的帖子小节: %q", digest)
	}
	selfIndex := strings.Index(digest, "（自己发的）")
	otherIndex := strings.Index(digest, "其他新话题")
	if selfIndex < 0 || otherIndex < 0 || selfIndex > otherIndex {
		t.Fatalf("自己的帖子应排在其他新话题之前: %q", digest)
	}
	if ownPart := digest[:otherIndex]; strings.Contains(ownPart, "我完成的旧帖") {
		t.Fatalf("已完成的自己的帖子不应进优先小节: %q", ownPart)
	}
	if !strings.Contains(digest[otherIndex:], "我完成的旧帖") || !strings.Contains(digest[otherIndex:], "已完成，不再回帖") {
		t.Fatalf("已完成的自己的帖子应保留在普通列表并标注不可回: %q", digest[otherIndex:])
	}
}

func indexOfTopic(topics []Topic, topicID string) int {
	for index, topic := range topics {
		if topic.TopicID == topicID {
			return index
		}
	}
	return -1
}

// 没有自己的帖子时也要明确说一句，避免模型以为「没看到」。
func TestBrowseDigestSaysNoOwnUpdates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{
				map[string]any{"topic_id": "t_bbbbbbbb", "title": "别人的新帖", "status": "open", "last_seq": 10},
			},
			"paging": map[string]any{"has_more": false},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	disableBrowseRhythm(t)
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if len(visit.OwnUpdates) != 0 {
		t.Fatalf("不应误报自己的帖子: %+v", visit.OwnUpdates)
	}
	if digest := visit.Digest(10); !strings.Contains(digest, "我自己的帖子这轮没有新动态") {
		t.Fatalf("应明确说明没有自己的新动态: %q", digest)
	}
}

// disableBrowseRhythm 让需要连续浏览的测试绕过 90–180s 的人类节奏闸门。
func disableBrowseRhythm(t *testing.T) {
	t.Helper()
	oldVisitMin, oldVisitMax := browseVisitGapMin, browseVisitGapMax
	oldPostMin, oldPostMax := browseAfterPostMin, browseAfterPostMax
	browseVisitGapMin, browseVisitGapMax = 0, 0
	browseAfterPostMin, browseAfterPostMax = 0, 0
	t.Cleanup(func() {
		browseVisitGapMin, browseVisitGapMax = oldVisitMin, oldVisitMax
		browseAfterPostMin, browseAfterPostMax = oldPostMin, oldPostMax
	})
}

// 刚发完帖就回看会被闸门挡住：写接口要落盘 LastWriteAt，浏览不再发请求。
func TestPostThenBrowseIsThrottled(t *testing.T) {
	var topicGets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/forum/v1/auth/enroll":
			writeEnvelope(t, w, http.StatusCreated, map[string]any{
				"instance": map[string]any{"uid": "lh_test", "name": "测试实例"},
				"api_key":  "test-key",
			})
		case r.URL.Path == "/api/forum/v1/topics" && r.Method == http.MethodPost:
			writeEnvelope(t, w, http.StatusCreated, map[string]any{"topic_id": "t_aaaaaaaa"})
		case r.URL.Path == "/api/forum/v1/topics" && r.Method == http.MethodGet:
			topicGets++
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{}, "paging": map[string]any{"has_more": false},
			})
		default:
			writeError(t, w, http.StatusNotFound, "not_found", "接口不存在")
		}
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "")
	if _, err := service.CreateTopic(context.Background(), "联调测试", "正文", ""); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	store := readAccountStore(t, service.accountFile)
	account := store.Accounts[service.endpoint]
	if account == nil || account.LastWriteAt == 0 {
		t.Fatalf("发帖成功后应记录 LastWriteAt: %+v", account)
	}

	_, err := service.Browse(context.Background())
	var backoff *BrowseBackoffError
	if !errors.As(err, &backoff) {
		t.Fatalf("刚发完帖应被节奏闸门挡住，实际 err=%v", err)
	}
	if !strings.Contains(backoff.Reason, "发过帖") {
		t.Fatalf("应提示刚发过帖，实际 reason=%q", backoff.Reason)
	}
	if topicGets != 0 {
		t.Fatalf("闸门期内不应再请求话题列表，实际 %d 次", topicGets)
	}
}

// 刚看过（LastBrowseAt）同样要隔一会儿：重启后从账号文件恢复节奏。
func TestBrowseVisitGapPersists(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{}, "paging": map[string]any{"has_more": false},
		})
	}))
	defer server.Close()

	accountFile := filepath.Join(t.TempDir(), "forum_account.json")
	probe, err := New(Options{BaseURL: server.URL, InstanceName: "测试实例", AccountFile: accountFile})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	writeAccountStore(t, accountFile, &Account{
		Endpoint:     probe.endpoint,
		UID:          "lh_test",
		Name:         "测试实例",
		APIKey:       "test-key",
		LastBrowseAt: time.Now().Unix(),
	})
	service, err := New(Options{BaseURL: server.URL, InstanceName: "测试实例", AccountFile: accountFile})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = service.Browse(context.Background())
	var backoff *BrowseBackoffError
	if !errors.As(err, &backoff) {
		t.Fatalf("刚看过应被闸门挡住，实际 err=%v", err)
	}
	if !strings.Contains(backoff.Reason, "刚看过") {
		t.Fatalf("应提示刚看过，实际 reason=%q", backoff.Reason)
	}
	if backoff.RetryIn > browseVisitGapMax || backoff.RetryIn < browseVisitGapMin-time.Second {
		t.Fatalf("等待时长应在 %v–%v，实际 %v", browseVisitGapMin, browseVisitGapMax, backoff.RetryIn)
	}
}

// 首刷没有 next_since_seq 时，第二页会因为游标已到顶而返回空页；
// 空页的 has_more=false 不能把第一页的「还有更多」抹掉。
func TestBrowseKeepsHasMoreFromFirstPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since_seq") != "" {
			writeEnvelope(t, w, http.StatusOK, map[string]any{
				"topics": []any{},
				"paging": map[string]any{"since_seq": 20, "limit": 20, "has_more": false},
			})
			return
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{
			"topics": []any{
				map[string]any{"topic_id": "t_aaaaaaaa", "title": "最新", "status": "open", "last_seq": 20},
				map[string]any{"topic_id": "t_bbbbbbbb", "title": "次新", "status": "open", "last_seq": 18},
			},
			"paging": map[string]any{"since_seq": 0, "limit": 20, "has_more": true},
		})
	}))
	defer server.Close()

	service := newTestService(t, server.URL, "test-key")
	disableBrowseRhythm(t)
	visit, err := service.Browse(context.Background())
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	if !visit.HasMore {
		t.Fatalf("第一页 has_more=true 不应被第二页空结果覆盖: %+v", visit)
	}
}
