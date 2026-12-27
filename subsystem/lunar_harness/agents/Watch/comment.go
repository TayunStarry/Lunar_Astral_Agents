package Watch

// comment.go 观影工具的视频评论：评论内容为月华看完视频后的第一句发言，
// 并 @1~3 个特别关注；未登录时跳过。

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// commentTask 一条待发表的视频评论目标。
type commentTask struct {
	Aid      int64
	Link     string
	Title    string
	QueuedAt time.Time
}

var (
	commentMu      sync.Mutex
	pendingComment *commentTask
	// commentPostHook 真正执行评论发布的函数（测试可替换）。
	commentPostHook = postPendingComment
	// specialFollowsHook 读取特别关注列表（测试可替换）。
	specialFollowsHook = bilibili.SpecialFollows
	// replyPostHook 发布评论（测试可替换）。
	replyPostHook = bilibili.PostReply
	// commentSession 读取常驻 B 站会话（测试可替换）。
	commentSession = func() commentPage { return bilibili.Default() }
)

// commentPage 发布评论所需的页面能力。
type commentPage interface {
	bilibili.Page
	LoggedIn() bool
}

// queueComment 记下刚看完的视频：月华接下来所说的第一句话将作为评论发出。
func queueComment(aid int64, link, title string) {
	if aid <= 0 {
		return
	}
	commentMu.Lock()
	pendingComment = &commentTask{Aid: aid, Link: link, Title: title, QueuedAt: time.Now()}
	commentMu.Unlock()
}

// CommentOnSpeech 月华发言回调：若存在刚看完的视频，则把这句话作为视频评论发出。
//
// persona 仅接受月华；空内容不消费待评论状态。
func CommentOnSpeech(persona, text string) {
	if persona != agentinfo.PersonaLunar {
		return
	}
	speech := strings.TrimSpace(text)
	if speech == "" {
		return
	}
	commentMu.Lock()
	task := pendingComment
	if task != nil && time.Since(task.QueuedAt) > pendingCommentTTL {
		task = nil
	}
	pendingComment = nil
	commentMu.Unlock()
	if task == nil {
		return
	}
	go commentPostHook(*task, speech)
}

// postPendingComment 发布评论：未登录跳过；登录则随机 @1~3 个特别关注。
func postPendingComment(task commentTask, speech string) {
	session := commentSession()
	if session == nil || !session.LoggedIn() {
		logger.Info(Module, "B 站未登录，跳过视频评论")
		return
	}
	targets, err := specialFollowsHook(session)
	if err != nil {
		logger.Warn(Module, "读取特别关注失败（评论不带 @）: %v", err)
		targets = nil
	}
	chosen := chooseMentionTargets(targets, randIntn)
	message := formatCommentMessage(speech, chosen)
	req := bilibili.ReplyRequest{
		Type:    1,
		Oid:     strconv.FormatInt(task.Aid, 10),
		Message: message,
		Targets: chosen,
	}
	if err := replyPostHook(session, req); err != nil {
		logger.Warn(Module, "发布视频评论失败（《%s》）: %v", task.Title, err)
		return
	}
	logger.Info(Module, "已发布视频评论（《%s》，@%d 人）", task.Title, len(chosen))
}

// chooseMentionTargets 从特别关注里随机挑 1~3 人。
func chooseMentionTargets(all []bilibili.MentionTarget, pick func(int) int) []bilibili.MentionTarget {
	if len(all) == 0 {
		return nil
	}
	limit := len(all)
	if limit > maxCommentMentions {
		limit = maxCommentMentions
	}
	count := 1 + pick(limit) // 1..limit，最多 3 人
	pool := append([]bilibili.MentionTarget(nil), all...)
	for i := len(pool) - 1; i > 0; i-- {
		j := pick(i + 1)
		if j < 0 || j > i {
			j = 0
		}
		pool[i], pool[j] = pool[j], pool[i]
	}
	return pool[:count]
}

// formatCommentMessage 把 @ 目标拼进评论正文。
func formatCommentMessage(speech string, targets []bilibili.MentionTarget) string {
	var builder strings.Builder
	for _, target := range targets {
		if strings.TrimSpace(target.Name) == "" {
			continue
		}
		builder.WriteString("@")
		builder.WriteString(strings.TrimSpace(target.Name))
		builder.WriteString(" ")
	}
	builder.WriteString(strings.TrimSpace(speech))
	return strings.TrimSpace(builder.String())
}
