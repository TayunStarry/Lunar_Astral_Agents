package life

// bili.go B 站消息拉取、逐条投递与回帖。
//
// 拉取留在生活系统：把消息中心的回复与 @ 转成以对方真实昵称为发言人的未读消息，
// 只保留消息本体与回帖坐标，丢弃对方原评论、视频标题等关联上下文。
//
// 投递由 Tick 每次只取一条：一次拉到多条时会逐 Tick 一问一答地处理，
// 直到队列清空；回合进行中不预取。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// biliFallbackUser 取不到昵称时的兜底发言人：只在消息中心没给 user 字段时使用。
const biliFallbackUser = "B站用户"

// biliPublishAllowed 发布开关来源：config/bilibili.yaml 的 allow_publish，默认关闭。
//
// 关闭时 B 站只允许观看：不拉消息、不投递、不回帖，模型不会被告知有评论要回应。
var biliPublishAllowed = bilibili.AllowPublish

// PullBiliMessages 拉取消息中心并入待投递队列，返回队列长度。
func PullBiliMessages(ctx context.Context) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if !biliPublishAllowed() {
		return pendingBiliCount()
	}
	return biliPullHook(ctx)
}

// pullInbox 生产实现：常驻会话 → 读取回复与 @ → 去重入队。
//
// 拉取按 biliPullInterval 节流：生活激活很频繁，但消息中心不必每次激活都查。
func pullInbox(_ context.Context) int {
	now := time.Now()
	mu.Lock()
	if state.LastBiliPullAt > 0 && now.Sub(time.Unix(state.LastBiliPullAt, 0)) < biliPullInterval {
		pending := len(state.BiliPending)
		mu.Unlock()
		return pending
	}
	state.LastBiliPullAt = now.Unix()
	saveStateLocked()
	mu.Unlock()

	session := bilibili.Default()
	if !session.EnsureLoggedInOrWarn() {
		return pendingBiliCount()
	}
	fetched := make([]bilibili.InboxMessage, 0, 40)
	for _, kind := range []string{"reply", "at"} {
		items, err := bilibili.ReadInboxKind(session, kind, biliMaxPages)
		if err != nil {
			logger.Warn(Module, "[B站] 读取 %s 消息失败: %v", kind, err)
			continue
		}
		fetched = append(fetched, items...)
	}
	added := 0
	mu.Lock()
	seen := biliSeenSetLocked()
	replied := biliRepliedSetLocked()
	pendingKeys, pendingUsers := biliPendingSetsLocked()
	watermark := state.BiliWatermark
	accepted, seenIDs, newest := pickBiliCandidates(fetched, seen, replied, pendingKeys, pendingUsers, watermark)
	for _, id := range seenIDs {
		markBiliSeenLocked(id)
	}
	state.BiliPending = append(state.BiliPending, accepted...)
	added = len(accepted)
	if newest > state.BiliWatermark {
		state.BiliWatermark = newest
	}
	if added > 0 || newest > watermark || len(seenIDs) > 0 {
		saveStateLocked()
	}
	pending := len(state.BiliPending)
	mu.Unlock()
	if added > 0 {
		logger.Info(Module, "[B站] 新消息 %d 条入待投递队列，当前待投递 %d 条", added, pending)
	}
	return pending
}

// recentRecords 供规划使用的最近记忆摘要（当前只带愿望摘要，避免再引回「最近在做的事」）。
func recentRecords(wish string) []string {
	if strings.TrimSpace(wish) == "" {
		return nil
	}
	return []string{"近期愿望：" + wish}
}

// replyTargetOf 从消息中心条目推出回帖坐标。
func replyTargetOf(item bilibili.InboxMessage) bilibili.ReplyTarget {
	target := bilibili.ReplyTarget{
		Venue:     item.Venue,
		Type:      item.Type,
		Oid:       item.Oid,
		MessageID: item.MessageID,
	}
	// 回复我的：root 是根评论，parent 是对方那条评论；@我的：直接回在被 @ 的评论下。
	switch {
	case item.RootID != "" && item.SourceID != "" && item.RootID != item.SourceID:
		target.Root = item.RootID
		target.Parent = item.SourceID
	case item.SourceID != "":
		target.Root = item.SourceID
		target.Parent = item.SourceID
	}
	return target
}

// pendingBiliCount 待投递条数。
func pendingBiliCount() int {
	mu.Lock()
	defer mu.Unlock()
	return len(state.BiliPending)
}

// FillOneBiliMessage 取一条待投递消息交给对话者；队列为空或发布开关关闭时返回 false。
func FillOneBiliMessage() bool {
	// 先看队列：没有待投递消息时直接返回，不必每次 Tick 都去读发布开关
	// （5Hz 下这里是每秒 5 次，开关读取要读配置文件）。
	mu.Lock()
	queued := len(state.BiliPending) > 0
	mu.Unlock()
	if !queued || !biliPublishAllowed() {
		return false
	}
	mu.Lock()
	if len(state.BiliPending) == 0 {
		mu.Unlock()
		return false
	}
	message := state.BiliPending[0]
	state.BiliPending = state.BiliPending[1:]
	saveStateLocked()
	mu.Unlock()

	if !biliEnqueueHook(message) {
		// 投递失败放回队首，等下个 Tick 重试，绝不丢消息。
		mu.Lock()
		state.BiliPending = append([]BiliMessage{message}, state.BiliPending...)
		saveStateLocked()
		mu.Unlock()
		return false
	}
	return true
}

// QueueBiliReply 把人格的回帖正文发回原评论位置；失败入队重试。
//
// 同一个评论坐标只回一次：已经成功发过的坐标（含重启前发过的）直接跳过，
// 避免消息被重新投递或重试时在评论区留下两条一样的回复。
func QueueBiliReply(target bilibili.ReplyTarget, text string) {
	text = strings.TrimSpace(text)
	if text == "" || strings.TrimSpace(target.Oid) == "" {
		return
	}
	if !biliPublishAllowed() {
		logger.Info(Module, "[B站] 发布功能已关闭（allow_publish=false），不回帖")
		return
	}
	key := biliReplyKey(target)
	mu.Lock()
	already := key != "" && biliRepliedSetLocked()[key]
	mu.Unlock()
	if already {
		logger.Info(Module, "[B站] 这条评论已经回复过，跳过重复回帖: %s", key)
		return
	}
	task := BiliReplyTask{Target: target, Text: text}
	if err := biliPostHook(task); err != nil {
		logger.Warn(Module, "[B站] 回帖失败，已入队重试: %v", err)
		task.Attempts = 1
		task.LastError = err.Error()
		mu.Lock()
		state.BiliReplyPending = append(state.BiliReplyPending, task)
		saveStateLocked()
		mu.Unlock()
		return
	}
	mu.Lock()
	markBiliRepliedLocked(key)
	saveStateLocked()
	mu.Unlock()
}

// FlushBiliReplies 重试待回帖队列；达到上限的条目记录原因后放弃。
func FlushBiliReplies() {
	if !biliPublishAllowed() {
		return
	}
	mu.Lock()
	pending := append([]BiliReplyTask(nil), state.BiliReplyPending...)
	state.BiliReplyPending = nil
	saveStateLocked()
	mu.Unlock()
	if len(pending) == 0 {
		return
	}
	kept := make([]BiliReplyTask, 0, len(pending))
	for _, task := range pending {
		key := biliReplyKey(task.Target)
		if key != "" {
			mu.Lock()
			already := biliRepliedSetLocked()[key]
			mu.Unlock()
			if already {
				continue
			}
		}
		if err := biliPostHook(task); err == nil {
			mu.Lock()
			markBiliRepliedLocked(key)
			saveStateLocked()
			mu.Unlock()
			continue
		} else if task.Attempts+1 >= biliReplyMaxAttempts {
			logger.Warn(Module, "[B站] 回帖放弃（已尝试 %d 次）: %v", task.Attempts+1, err)
			continue
		} else {
			task.Attempts++
			task.LastError = err.Error()
			kept = append(kept, task)
		}
	}
	if len(kept) > 0 {
		mu.Lock()
		state.BiliReplyPending = append(state.BiliReplyPending, kept...)
		saveStateLocked()
		mu.Unlock()
	}
}

// postBiliReply 在对应页面上下文里发布评论。
func postBiliReply(task BiliReplyTask) error {
	session := bilibili.Default()
	if err := session.EnsureOpen(); err != nil {
		return err
	}
	navigateForTarget(session, task.Target)
	return bilibili.PostReply(session, bilibili.ReplyRequest{
		Type:    task.Target.Type,
		Oid:     task.Target.Oid,
		Root:    task.Target.Root,
		Parent:  task.Target.Parent,
		Message: task.Text,
	})
}

// navigateForTarget 跳到评论所在页面；跳转失败只提示，不阻断回帖。
func navigateForTarget(session *bilibili.Session, target bilibili.ReplyTarget) {
	var url string
	switch target.Venue {
	case "video":
		url = "https://www.bilibili.com/video/av" + target.Oid
	case "dynamic", "article":
		url = "https://t.bilibili.com/" + target.Oid
	default:
		return
	}
	if err := session.Navigate(url, 0); err != nil {
		logger.Warn(Module, "[B站] 跳转到 %s 失败（继续回帖）: %v", url, err)
	}
}
