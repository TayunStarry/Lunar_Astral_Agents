package Watch

// watch_test.go 简化观影链路的纯逻辑与评论发布用例。

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func TestWatchSearchKeyword(t *testing.T) {
	cases := map[string]string{
		"找一段深海纪录片，越安静越好": "深海纪录片",
		"想看猫咪视频":         "猫咪视频",
		"帮我找点美食，谢谢":      "美食",
		"随便":             "",
		"  ":             "",
	}
	for input, want := range cases {
		if got := watchSearchKeyword(input); got != want {
			t.Errorf("watchSearchKeyword(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestChooseMentionTargetsRange(t *testing.T) {
	all := []bilibili.MentionTarget{
		{Name: "A", UID: 1},
		{Name: "B", UID: 2},
		{Name: "C", UID: 3},
		{Name: "D", UID: 4},
		{Name: "E", UID: 5},
	}
	for _, pick := range []int{0, 1, 2} {
		got := chooseMentionTargets(all, func(int) int { return pick })
		if len(got) != pick+1 {
			t.Fatalf("pick=%d 应选 %d 人，实际 %d", pick, pick+1, len(got))
		}
		if len(got) > maxCommentMentions {
			t.Fatalf("最多 @%d 人，实际 %d", maxCommentMentions, len(got))
		}
		seen := make(map[int64]bool)
		for _, target := range got {
			if seen[target.UID] {
				t.Fatalf("不应重复选中同一人: %+v", got)
			}
			seen[target.UID] = true
		}
	}
	if got := chooseMentionTargets(nil, func(int) int { return 0 }); got != nil {
		t.Fatalf("没有特别关注时应返回空列表，实际 %+v", got)
	}
}

func TestFormatCommentMessage(t *testing.T) {
	got := formatCommentMessage("  这段真好看 ", []bilibili.MentionTarget{{Name: "甲", UID: 1}, {Name: "乙", UID: 2}})
	if got != "@甲 @乙 这段真好看" {
		t.Fatalf("评论拼装异常: %q", got)
	}
}

type fakeCommentPage struct {
	loggedIn bool
}

func (p *fakeCommentPage) FetchText(method, target, contentType, body string, timeout time.Duration) (string, error) {
	return "{}", nil
}

func (p *fakeCommentPage) CSRFToken() string { return "csrf" }

func (p *fakeCommentPage) LoggedIn() bool { return p.loggedIn }

func resetCommentState(t *testing.T) {
	t.Helper()
	commentMu.Lock()
	pendingComment = nil
	commentMu.Unlock()
	t.Cleanup(func() {
		commentMu.Lock()
		pendingComment = nil
		commentMu.Unlock()
	})
}

func TestCommentOnSpeechPostsFirstSpeechOnly(t *testing.T) {
	resetCommentState(t)
	oldSession, oldFollows, oldReply, oldRand := commentSession, specialFollowsHook, replyPostHook, randIntn
	t.Cleanup(func() {
		commentSession, specialFollowsHook, replyPostHook, randIntn = oldSession, oldFollows, oldReply, oldRand
	})
	commentSession = func() commentPage { return &fakeCommentPage{loggedIn: true} }
	specialFollowsHook = func(bilibili.Fetcher) ([]bilibili.MentionTarget, error) {
		return []bilibili.MentionTarget{{Name: "甲", UID: 1}, {Name: "乙", UID: 2}}, nil
	}
	randIntn = func(int) int { return 0 }
	posted := make(chan bilibili.ReplyRequest, 4)
	replyPostHook = func(_ bilibili.Page, req bilibili.ReplyRequest) error {
		posted <- req
		return nil
	}

	queueComment(1001, "https://www.bilibili.com/video/BV1DLpF6r6pH", "测试视频")
	CommentOnSpeech(agentinfo.PersonaCrystal, "琉璃说话不应发评论")
	select {
	case req := <-posted:
		t.Fatalf("非月华发言不应发评论: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}

	CommentOnSpeech(agentinfo.PersonaLunar, "  这段真好看  ")
	select {
	case req := <-posted:
		if req.Oid != "1001" || req.Type != 1 {
			t.Fatalf("评论目标异常: %+v", req)
		}
		if !strings.Contains(req.Message, "这段真好看") {
			t.Fatalf("评论应包含第一句发言，实际 %q", req.Message)
		}
		if len(req.Targets) < 1 || len(req.Targets) > maxCommentMentions {
			t.Fatalf("应 @1~3 个特别关注，实际 %+v", req.Targets)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待评论发布超时")
	}

	CommentOnSpeech(agentinfo.PersonaLunar, "第二句话")
	select {
	case req := <-posted:
		t.Fatalf("第一句发言后不应再评论: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCommentSkippedWhenLoggedOut(t *testing.T) {
	resetCommentState(t)
	oldSession, oldReply := commentSession, replyPostHook
	t.Cleanup(func() { commentSession, replyPostHook = oldSession, oldReply })
	commentSession = func() commentPage { return &fakeCommentPage{loggedIn: false} }
	replyPostHook = func(bilibili.Page, bilibili.ReplyRequest) error {
		t.Fatal("未登录不应发布评论")
		return nil
	}
	postPendingComment(commentTask{Aid: 1001, Title: "测试视频"}, "这段真好看")
}

func TestCommentExpires(t *testing.T) {
	resetCommentState(t)
	commentMu.Lock()
	pendingComment = &commentTask{Aid: 1001, QueuedAt: time.Now().Add(-pendingCommentTTL - time.Second)}
	commentMu.Unlock()
	oldReply := replyPostHook
	replyPostHook = func(bilibili.Page, bilibili.ReplyRequest) error {
		t.Fatal("过期待评论不应发布")
		return nil
	}
	t.Cleanup(func() { replyPostHook = oldReply })
	CommentOnSpeech(agentinfo.PersonaLunar, "超时后的发言")
	time.Sleep(50 * time.Millisecond)
}

func setupWatchTest(t *testing.T) {
	t.Helper()
	origLocal, origArchive := config.LocalDir, config.ArchiveDBPath
	config.LocalDir = t.TempDir()
	config.ArchiveDBPath = filepath.Join(config.LocalDir, "database", "db", "handles.db")
	t.Cleanup(func() {
		watchCalls.Range(func(key, _ any) bool {
			watchCalls.Delete(key)
			return true
		})
		_ = resource.Close()
		config.LocalDir, config.ArchiveDBPath = origLocal, origArchive
	})
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		t.Fatalf("初始化句柄库失败: %v", err)
	}
}

// TestWatchVideoCachedDescriptionSkipsFreshWatch 视频页已有有效描述时直接复用，不再下载或视觉理解。
func TestWatchVideoCachedDescriptionSkipsFreshWatch(t *testing.T) {
	setupWatchTest(t)
	bvid := "BV1cG41157hx"
	page := videoLink(bvid)
	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      page,
		Title:    "发电动物",
		Origin:   resource.OriginToolOutput,
		KindHint: resource.KindVideo,
	})
	if err != nil {
		t.Fatalf("登记视频页失败: %v", err)
	}
	desc := "【切片观感】画面在讲电鳗发电。"
	if err := resource.SetDescription(admitted.ID, desc, resource.DescriptionSourceBilibiliWatch); err != nil {
		t.Fatalf("写入描述失败: %v", err)
	}
	oldFresh := watchFreshHook
	watchFreshHook = func(context.Context, string) (Result, error) {
		t.Fatal("已有有效描述时不应重新观看")
		return Result{}, nil
	}
	t.Cleanup(func() { watchFreshHook = oldFresh })

	got, err := watchVideo(context.Background(), bvid)
	if err != nil {
		t.Fatalf("复用描述失败: %v", err)
	}
	if got.Handle != admitted.Handle || got.Impression != desc || got.Title != "发电动物" {
		t.Fatalf("应返回既有句柄与描述，实际 %+v", got)
	}
	if strings.Contains(got.Text(), "0.0–0.0") {
		t.Fatalf("复用结果不应输出虚假的 0–0 秒观看区间: %q", got.Text())
	}
}

// TestCachedVideoResultRequiresDescription 未写过描述的视频页不能命中缓存。
func TestCachedVideoResultRequiresDescription(t *testing.T) {
	setupWatchTest(t)
	bvid := "BV1cG41157hx"
	if _, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      videoLink(bvid),
		Title:    "发电动物",
		Origin:   resource.OriginToolOutput,
		KindHint: resource.KindVideo,
	}); err != nil {
		t.Fatalf("登记视频页失败: %v", err)
	}
	if _, ok := cachedVideoResult(bvid); ok {
		t.Fatal("没有描述时不应命中缓存")
	}
}

// TestWatchVideoCoalescesConcurrentCalls 同一 BV 并发观看只执行一次完整观看流程。
func TestWatchVideoCoalescesConcurrentCalls(t *testing.T) {
	setupWatchTest(t)
	bvid := "BV1cG41157hx"
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	oldFresh := watchFreshHook
	watchFreshHook = func(ctx context.Context, got string) (Result, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
		handle, err := storeVideoSummary(got, "发电动物", "【切片观感】并发共享描述。")
		if err != nil {
			return Result{}, err
		}
		return Result{
			Title:      "发电动物",
			Bvid:       got,
			Link:       videoLink(got),
			Handle:     handle,
			Impression: "【切片观感】并发共享描述。",
		}, nil
	}
	t.Cleanup(func() { watchFreshHook = oldFresh })

	type outcome struct {
		res Result
		err error
	}
	results := make(chan outcome, 2)
	go func() {
		r, err := watchVideo(context.Background(), bvid)
		results <- outcome{res: r, err: err}
	}()
	<-started
	go func() {
		r, err := watchVideo(context.Background(), bvid)
		results <- outcome{res: r, err: err}
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)

	var first Result
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("观看失败: %v", got.err)
		}
		if i == 0 {
			first = got.res
			continue
		}
		if got.res.Handle != first.Handle || got.res.Impression != first.Impression {
			t.Fatalf("并发结果应一致: first=%+v second=%+v", first, got.res)
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("同一 BV 并发观看应只执行一次完整流程，实际 %d 次", n)
	}
}
