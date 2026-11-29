package life

// bili_reply_test.go 回帖幂等：同一条评论不因重复通知、重启或重试被回复两次。

import (
	"context"
	"errors"
	"testing"

	"LunarSubsystem/LunarHarness/engine/bilibili"
)

// stubBiliPost 替换回帖实现，记录发布次数与正文。
func stubBiliPost(t *testing.T, err error) (*int, *[]string) {
	t.Helper()
	previous := biliPostHook
	calls := 0
	texts := make([]string, 0, 2)
	biliPostHook = func(task BiliReplyTask) error {
		calls++
		texts = append(texts, task.Text)
		return err
	}
	t.Cleanup(func() { biliPostHook = previous })
	return &calls, &texts
}

// simulateRestart 丢掉内存状态并从磁盘重新载入，等价于重启进程。
func simulateRestart(t *testing.T) {
	t.Helper()
	mu.Lock()
	saveStateLocked()
	state = State{Version: 1}
	loadStateLocked()
	mu.Unlock()
}

func testTarget() bilibili.ReplyTarget {
	return bilibili.ReplyTarget{
		Venue: "video", Type: 1, Oid: "117550033672936",
		Root: "319667549377", Parent: "319667549377",
		MessageID: "1198453405310986",
	}
}

// TestBiliReplyIsIdempotent 同一坐标连续回两次，只发布一次。
func TestBiliReplyIsIdempotent(t *testing.T) {
	resetState(t)
	calls, _ := stubBiliPost(t, nil)

	QueueBiliReply(testTarget(), "第一条回复")
	QueueBiliReply(testTarget(), "第二条回复")

	if *calls != 1 {
		t.Fatalf("同一坐标只应发布 1 次，实际 %d 次", *calls)
	}
}

// TestBiliReplySurvivesRestart 重启后不会对已回过的评论再回一次。
func TestBiliReplySurvivesRestart(t *testing.T) {
	resetState(t)
	calls, _ := stubBiliPost(t, nil)

	QueueBiliReply(testTarget(), "回复")
	simulateRestart(t)

	QueueBiliReply(testTarget(), "回复")
	if *calls != 1 {
		t.Fatalf("重启后不应重复发布，实际 %d 次", *calls)
	}
}

// TestBiliReplyRetryAfterRestartPostsOnce 失败的条目重启后重试成功一次，再重试不再发布。
func TestBiliReplyRetryAfterRestartPostsOnce(t *testing.T) {
	resetState(t)
	failing, _ := stubBiliPost(t, errors.New("页面打不开"))

	QueueBiliReply(testTarget(), "回复")
	if *failing != 1 {
		t.Fatalf("首次发布应尝试 1 次，实际 %d 次", *failing)
	}
	if pending := len(state.BiliReplyPending); pending != 1 {
		t.Fatalf("失败后应入待重试队列，实际 %d 条", pending)
	}

	simulateRestart(t)
	okCalls, _ := stubBiliPost(t, nil)
	FlushBiliReplies()
	if *okCalls != 1 {
		t.Fatalf("重启后重试应发布 1 次，实际 %d 次", *okCalls)
	}

	simulateRestart(t)
	again, _ := stubBiliPost(t, nil)
	FlushBiliReplies()
	if *again != 0 {
		t.Fatalf("已成功发布过的坐标不应再重试，实际 %d 次", *again)
	}
}

// TestBiliPublishDisabledIsReadOnly 发布开关关闭时只允许观看：不拉消息、不投递、不回帖。
func TestBiliPublishDisabledIsReadOnly(t *testing.T) {
	resetState(t)
	biliPublishAllowed = func() bool { return false }
	pulls := 0
	previousPull := biliPullHook
	biliPullHook = func(context.Context) int {
		pulls++
		return 1
	}
	t.Cleanup(func() { biliPullHook = previousPull })

	if pending := PullBiliMessages(context.Background()); pending != 0 {
		t.Fatalf("关闭发布时不应拉消息，实际队列 %d 条", pending)
	}
	if pulls != 0 {
		t.Fatal("关闭发布时不应触发拉取实现")
	}

	mu.Lock()
	state.BiliPending = []BiliMessage{{MessageID: "1", User: "小明", Body: "有评论", Target: bilibili.ReplyTarget{Oid: "100"}}}
	mu.Unlock()
	if FillOneBiliMessage() {
		t.Fatal("关闭发布时不应把 B 站消息投递给对话者")
	}
	if pendingBiliCount() != 1 {
		t.Fatal("未投递的消息应留在队列里")
	}

	calls, _ := stubBiliPost(t, nil)
	QueueBiliReply(testTarget(), "回复")
	if *calls != 0 {
		t.Fatal("关闭发布时不应回帖")
	}
}

// TestBiliReplyKeyCollapsesReplyAndAt 回复通知与 @ 通知指向同一条评论时得到同一个键。
func TestBiliReplyKeyCollapsesReplyAndAt(t *testing.T) {
	source := "319667549377"
	reply := bilibili.ReplyTarget{Venue: "video", Type: 1, Oid: "100", Root: "200", Parent: source}
	mention := bilibili.ReplyTarget{Venue: "video", Type: 1, Oid: "100", Root: source, Parent: source}
	if biliReplyKey(reply) != biliReplyKey(mention) {
		t.Fatalf("同一条评论的两个通知应折叠成同一个键: %q vs %q", biliReplyKey(reply), biliReplyKey(mention))
	}
	other := bilibili.ReplyTarget{Venue: "video", Type: 1, Oid: "100", Root: source, Parent: "399999"}
	if biliReplyKey(other) == biliReplyKey(mention) {
		t.Fatal("不同评论不应折叠成同一个键")
	}
}
