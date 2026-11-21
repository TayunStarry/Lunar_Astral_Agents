package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
)

// biliCommentApproval 主动评论 / @ 人时进待确认队列的载荷。
type biliCommentApproval struct {
	AID         int64            `json:"aid"`
	BVID        string           `json:"bvid"`
	Title       string           `json:"title"`
	Content     string           `json:"content"`
	Mentions    []string         `json:"mentions,omitempty"` // 已经解析成 uid 的 mid
	AtNameToMid map[string]int64 `json:"at_name_to_mid,omitempty"`
	Test        bool             `json:"test"`
}

func sanitizeBiliComment(s string) string {
	s = cleanText(s, 400)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// resolveBiliMentions 把模型写的名字/关系换成白名单里的 uid。
func (w *Watcher) resolveBiliMentions(raw []string) ([]config.PsycheBiliMentionTarget, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	w.stateMu.Lock()
	list := append([]config.PsycheBiliMentionTarget(nil), w.biliMentionWhitelist...)
	w.stateMu.Unlock()
	if len(list) == 0 {
		return nil, fmt.Errorf("白名单为空，不能主动 @ 人")
	}

	var out []config.PsycheBiliMentionTarget
	seen := map[string]bool{}
	for _, name := range raw {
		key := normalizeBiliName(name)
		if key == "" {
			continue
		}
		uid := strings.TrimSpace(name)
		var matches []config.PsycheBiliMentionTarget
		for _, m := range list {
			if normalizeBiliName(m.Name) == key ||
				normalizeBiliName(m.Relation) == key ||
				strings.TrimSpace(m.Mid) == uid {
				matches = append(matches, m)
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("名单里没有 %q，不能 @ 这个人", name)
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("%q 对应多个人，请写名字而不是关系", name)
		}
		hit := matches[0]
		dedupeKey := hit.Mid
		if dedupeKey == "" {
			dedupeKey = normalizeBiliName(hit.Name)
		}
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true
		out = append(out, hit)
		if len(out) >= 3 {
			break
		}
	}
	return out, nil
}

// normalizeBiliName 去掉昵称里的装饰符号和空格，只留下文字和数字。
// 模型常把"-月白清风-"写成"月白清风"，这样也能对上白名单。
func normalizeBiliName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// biliAtTokenRe 匹配正文里的 @名字；遇到空白和常见中文标点就截断。
var biliAtTokenRe = regexp.MustCompile(`@[^\s@，。！？、,.!?：:；;（）()【】\[\]]+`)

// prepareBiliMessage 保留她自己放的 @ 位置，只把写法换成白名单里的正式昵称，
// 并生成 B 站真正会发通知的 at_name_to_mid。
func prepareBiliMessage(text string, mentions []config.PsycheBiliMentionTarget) (string, map[string]int64) {
	text = strings.TrimSpace(text)
	at := make(map[string]int64)
	for _, m := range mentions {
		official := strings.TrimSpace(m.Name)
		mid, err := strconv.ParseInt(strings.TrimSpace(m.Mid), 10, 64)
		if official == "" || err != nil || mid <= 0 {
			continue
		}
		relation := strings.TrimSpace(m.Relation)
		matched := false
		text = biliAtTokenRe.ReplaceAllStringFunc(text, func(tag string) string {
			token := strings.TrimPrefix(tag, "@")
			if biliNameMatches(token, official) || biliNameMatches(token, relation) {
				matched = true
				return "@" + official
			}
			return tag
		})
		if matched || strings.Contains(text, "@"+official) {
			at[official] = mid
			continue
		}
		// 模型在 at 里点名了，但正文没写出来：补在末尾，保证 B 站真的发通知。
		if text == "" {
			text = "@" + official + " "
		} else {
			text += " @" + official + " "
		}
		at[official] = mid
	}
	return text, at
}

func biliNameMatches(a, b string) bool {
	na, nb := normalizeBiliName(a), normalizeBiliName(b)
	return na != "" && na == nb
}

// stayOnVideoPage 先像普通观众一样打开视频页、随机停留、上报进度。
// 停留时间按秒随机，避免所有观看都以完全相同的节奏开始。
func (w *Watcher) stayOnVideoPage(ctx context.Context, bvid string, aid, cid int64, minSec, maxSec int) int {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return 0
	}
	if err := w.client.VisitVideoPage(ctx, bvid); err != nil {
		logger.Sugar.Debugw("[心灵] 打开视频页失败", "bvid", bvid, "error", err)
	}
	if maxSec <= minSec {
		maxSec = minSec + 1
	}
	dwellSec := minSec + rand.Intn(maxSec-minSec+1)
	select {
	case <-time.After(time.Duration(dwellSec) * time.Second):
	case <-ctx.Done():
		return 0
	}
	if aid > 0 && cid > 0 {
		_ = w.client.ReportWatch(ctx, bvid, aid, cid, dwellSec)
	}
	return dwellSec
}

// warmUpBeforeWatch 看片前先在视频页停留 30~90 秒，再开始抽帧/总结，
// 这样"停留 → 看视频 → 评论"的顺序和普通观众一致。
func (w *Watcher) warmUpBeforeWatch(ctx context.Context, info *VideoInfo) {
	if info == nil {
		return
	}
	w.stayOnVideoPage(ctx, info.BVID, info.AID, info.CID, 30, 90)
}

// warmUpBeforeReply 回复别人前也先打开视频页停一会儿，但不用像看片那么久。
func (w *Watcher) warmUpBeforeReply(ctx context.Context, bvid string) {
	if info, err := w.client.View(ctx, bvid); err == nil {
		w.stayOnVideoPage(ctx, bvid, info.AID, info.CID, 15, 45)
		return
	}
	w.stayOnVideoPage(ctx, bvid, 0, 0, 15, 45)
}

// reportWatchDone 看完后再补一次进度上报，让历史记录里的观看时长和实际停留对得上。
func (w *Watcher) reportWatchDone(ctx context.Context, info *VideoInfo, elapsedSec int) {
	if info == nil || elapsedSec <= 0 {
		return
	}
	if info.Duration > 0 && elapsedSec > info.Duration {
		elapsedSec = info.Duration
	}
	_ = w.client.ReportWatch(ctx, info.BVID, info.AID, info.CID, elapsedSec)
}

// verifyBiliCommentVisibility 发完后用登录态复查评论是否只有自己可见，
// 看不到就保持 review，过一段时间再复查一次。
// B 站未登录只能看极少量评论，所以不再用匿名列表判断"别人能不能看到"。
func (w *Watcher) verifyBiliCommentVisibility(outboxID, aid int64, root, rpid int64) {
	if outboxID <= 0 || rpid <= 0 {
		return
	}
	// 第一次 3 分钟后（太早状态还没更新），第二次隔 30 分钟再确认。
	for i, wait := range []time.Duration{3 * time.Minute, 30 * time.Minute} {
		time.Sleep(wait)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		restricted, state, attr, verr := w.client.CommentRestricted(ctx, aid, root, rpid)
		cancel()
		if verr != nil {
			logger.Sugar.Debugw("[心灵] 复查评论状态失败", "rpid", rpid, "error", verr)
			continue
		}
		if !restricted {
			_ = w.store.UpdateBiliOutbox(outboxID, "sent", rpid, "")
			logger.Sugar.Infow("[心灵] 评论已确认公开", "aid", aid, "rpid", rpid)
			return
		}
		if i == 0 {
			// 第一次就发现仅自己可见：先标记，等第二次复查。
			_ = w.store.UpdateBiliOutbox(outboxID, "review", rpid,
				fmt.Sprintf("仅自己可见，state=%d attr=%d，30 分钟后再复查", state, attr))
			logger.Sugar.Warnw("[心灵] 评论只有自己可见，等会儿再复查",
				"aid", aid, "rpid", rpid, "state", state, "attr", attr)
			continue
		}
		_ = w.store.UpdateBiliOutbox(outboxID, "review", rpid,
			fmt.Sprintf("仅自己可见，state=%d attr=%d，可能被折叠/风控", state, attr))
		logger.Sugar.Warnw("[心灵] 评论两次复查都只有自己可见，可能被折叠/风控",
			"aid", aid, "rpid", rpid, "root", root, "state", state, "attr", attr)
	}
}

// biliSleeping 当前是否在她的睡眠窗口内；睡觉时不回复 B 站消息。
func (w *Watcher) biliSleeping() bool {
	w.stateMu.Lock()
	enabled, start, end := w.sleepEnabled, w.sleepStart, w.sleepEnd
	w.stateMu.Unlock()
	return enabled && inSleepWindow(time.Now(), start, end)
}

func (w *Watcher) biliWriteAllowed() bool {
	w.stateMu.Lock()
	minSec := w.biliMinCommentSec
	w.stateMu.Unlock()
	if minSec <= 0 {
		minSec = 300
	}
	last := w.store.LastBiliOutboxAt()
	return last <= 0 || time.Now().Unix()-last >= int64(minSec)
}

func (w *Watcher) biliTestModeOn() bool {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	return w.biliTestMode
}

func (w *Watcher) biliRequireApprovalOn() bool {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	return w.biliRequireApproval
}

// replyBiliEvent 直接回复一条 @/回复（回复不受审批限制）。
// 回复本身不会自动 @ 人；mentions 是模型自愿从白名单里挑的额外 @。
func (w *Watcher) replyBiliEvent(ctx context.Context, ev *BiliEvent, text string, mentions []config.PsycheBiliMentionTarget) error {
	if ev == nil || ev.AID <= 0 {
		return fmt.Errorf("这条互动没有可回复的视频")
	}
	if w.biliSleeping() {
		return fmt.Errorf("现在是睡觉时间，醒了再回")
	}
	text = sanitizeBiliComment(text)
	if text == "" {
		return fmt.Errorf("回复内容为空")
	}
	if !w.biliWriteAllowed() {
		return fmt.Errorf("刚发过评论，先等一会儿")
	}

	root := firstPositive(ev.RootRpid, ev.Rpid)
	parent := ev.Rpid
	message, atNameToMid := prepareBiliMessage(text, mentions)

	w.warmUpBeforeReply(ctx, ev.BVID)
	test := w.biliTestModeOn()
	res, err := w.client.PostComment(ctx, ev.BVID, ev.AID, root, parent, message, atNameToMid)
	if err != nil {
		// 发失败也留一条记录：WebUI 里能看到她想在哪个视频下回什么、为什么没发出去。
		_, _ = w.store.AddBiliOutbox(BiliOutbox{
			EventID: ev.ID, Kind: "reply", AID: ev.AID, BVID: ev.BVID,
			VideoTitle: ev.VideoTitle, RootRpid: root, ParentRpid: parent,
			Content: message, Status: "failed", Test: test, Error: err.Error(),
		})
		return err
	}
	outboxID, _ := w.store.AddBiliOutbox(BiliOutbox{
		EventID: ev.ID, Kind: "reply", AID: ev.AID, BVID: ev.BVID,
		VideoTitle: ev.VideoTitle, RootRpid: root, ParentRpid: parent,
		Rpid: res.Rpid, Content: message, Status: "review", Test: test,
	})
	// 先当"审核中"，确认公开后再改成 sent。
	if outboxID > 0 {
		go w.verifyBiliCommentVisibility(outboxID, ev.AID, root, res.Rpid)
	}
	_ = w.store.SetBiliEventStatus(ev.ID, "handled")
	_, _ = w.insertAct(Act{
		Activity: "bilibili_social", Target: ev.BVID,
		Title: "回复 " + cleanText(ev.ActorName, 20), OK: true, Note: cleanText(text, 60),
	})
	w.addThought("activity_done", fmt.Sprintf("在《%s》下面回了%s一句。",
		cleanText(ev.VideoTitle, 30), cleanText(ev.ActorName, 20)))
	logger.Sugar.Infow("[心灵] 已回复 B 站互动", "event", ev.ID, "aid", ev.AID)
	return nil
}

// commentAfterWatch 把看片那次模型调用里已经决定好的评论落库/发出，
// 并把"看完了 + 感受 + 有没有评论"合成一条完整的总结念头。
func (w *Watcher) commentAfterWatch(info VideoInfo, sum Summary, note string) {
	base := fmt.Sprintf("《%s》看完了，%s", cleanText(info.Title, 40), cleanText(note, 60))
	comment := strings.TrimSpace(sum.Comment)
	if comment == "" {
		w.addThought("activity_done", joinThought(base, "这次没评论。"))
		return
	}

	// 评论里可以顺手 @ 白名单里的人；位置由她自己写在正文里。
	mentions := w.commentMentions(sum, comment)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	approval, err := w.submitBiliComment(ctx, &info, mentions, comment)
	switch {
	case err != nil:
		logger.Sugar.Warnw("[心灵] 看完视频后评论失败", "bvid", info.BVID, "error", err)
		w.addThought("activity_done", joinThought(base,
			"想发个评论「"+cleanText(comment, 40)+"」，但没发出去（"+cleanText(err.Error(), 50)+"）。"))
	case approval:
		w.addThought("activity_done", joinThought(base, "写了个评论「"+cleanText(comment, 40)+"」，等你点头。"))
	default:
		w.addThought("activity_done", joinThought(base, "并发了个「"+cleanText(comment, 40)+"」的评论。"))
	}
}

// commentMentions 决定这条评论要 @ 谁：
// 只用模型明确选的人；没选就是没选，不自动补 @。
func (w *Watcher) commentMentions(sum Summary, comment string) []config.PsycheBiliMentionTarget {
	var raw []string
	for _, name := range sum.At {
		if strings.EqualFold(strings.TrimSpace(name), "none") {
			continue
		}
		raw = append(raw, name)
	}
	if len(raw) == 0 {
		raw = extractBiliAtNames(comment)
	}
	if len(raw) > 0 {
		if resolved, err := w.resolveBiliMentions(raw); err == nil && len(resolved) > 0 {
			// B 站评论区对"一条评论 @ 一串人"很敏感，只保留第一个。
			return resolved[:1]
		}
	}
	// 模型没选（或写的名字不在白名单）时，从白名单里随机补一个。
	// 只在评论已经决定要发的时候走到这里，不会因此强迫她评论。
	w.stateMu.Lock()
	list := append([]config.PsycheBiliMentionTarget(nil), w.biliMentionWhitelist...)
	w.stateMu.Unlock()
	if len(list) == 0 {
		return nil
	}
	return []config.PsycheBiliMentionTarget{list[rand.Intn(len(list))]}
}

func extractBiliAtNames(text string) []string {
	var out []string
	for _, tag := range biliAtTokenRe.FindAllString(text, -1) {
		name := strings.TrimPrefix(tag, "@")
		if name == "" {
			continue
		}
		out = append(out, name)
		if len(out) >= 1 {
			break
		}
	}
	return out
}

// joinThought 把"看完了，感受"和后面的补充合成一句话：
// 感受本身已经用句号收尾时直接接上，避免出现"。；"这种别扭的标点。
func joinThought(base, suffix string) string {
	base = strings.TrimSpace(base)
	suffix = strings.TrimSpace(suffix)
	if base == "" {
		return suffix
	}
	if suffix == "" {
		return base
	}
	r := []rune(base)
	if strings.ContainsRune("。！？!?…", r[len(r)-1]) {
		return base + suffix
	}
	return base + "；" + suffix
}

// submitBiliComment 把评论交给审批队列或直接发出；approval=true 表示进了待确认。
func (w *Watcher) submitBiliComment(ctx context.Context, info *VideoInfo, mentions []config.PsycheBiliMentionTarget, text string) (bool, error) {
	if info == nil || info.AID <= 0 {
		return false, fmt.Errorf("没有要评论的视频")
	}
	text = sanitizeBiliComment(text)
	if text == "" {
		return false, fmt.Errorf("评论内容为空")
	}
	message, atNameToMid := prepareBiliMessage(text, mentions)

	if w.biliRequireApprovalOn() {
		mids := make([]string, 0, len(mentions))
		for _, m := range mentions {
			mids = append(mids, m.Mid)
		}
		payload, _ := json.Marshal(biliCommentApproval{
			AID: info.AID, BVID: info.BVID, Title: info.Title,
			Content: message, Mentions: mids, AtNameToMid: atNameToMid, Test: w.biliTestModeOn(),
		})
		detail := fmt.Sprintf("在《%s》下评论：%s", cleanText(info.Title, 24), cleanText(message, 80))
		_, err := w.RequestApproval("bilibili_comment", detail, string(payload))
		return true, err
	}
	return false, w.postBiliCommentNow(ctx, info.AID, info.BVID, info.Title, 0, 0, message, atNameToMid, w.biliTestModeOn(), 0)
}

func (w *Watcher) postBiliCommentNow(ctx context.Context, aid int64, bvid, title string, root, parent int64, message string, atNameToMid map[string]int64, test bool, eventID int64) error {
	if !w.biliWriteAllowed() {
		return fmt.Errorf("刚发过评论，先等一会儿")
	}
	res, err := w.client.PostComment(ctx, bvid, aid, root, parent, message, atNameToMid)
	if err != nil {
		return err
	}
	outboxID, _ := w.store.AddBiliOutbox(BiliOutbox{
		EventID: eventID, Kind: "comment", AID: aid, BVID: bvid, VideoTitle: title,
		RootRpid: root, ParentRpid: parent, Rpid: res.Rpid,
		Content: message, Status: "review", Test: test,
	})
	// 先当"审核中"，确认公开后再改成 sent；顶层评论和楼中楼都要验证。
	if outboxID > 0 {
		go w.verifyBiliCommentVisibility(outboxID, aid, root, res.Rpid)
	}
	_, _ = w.insertAct(Act{
		Activity: "bilibili_social", Target: bvid,
		Title: "评论《" + cleanText(title, 24) + "》", OK: true, Note: cleanText(message, 60),
	})
	logger.Sugar.Infow("[心灵] 已在 B 站发评论", "aid", aid, "rpid", res.Rpid)
	return nil
}

// CleanupBiliTestComments 删除测试期发出去的评论/回复。
func (w *Watcher) CleanupBiliTestComments(ctx context.Context) (int, error) {
	list, err := w.store.BiliOutbox("", 100, true)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, o := range list {
		// 已经撤回过的、或根本没发出去的测试记录，只清本地行。
		if o.Status == "deleted" || o.Rpid <= 0 || o.AID <= 0 ||
			(o.Status != "sent" && o.Status != "review") {
			if derr := w.store.DeleteBiliOutbox(o.ID); derr == nil {
				deleted++
			}
			continue
		}
		// 正常发出的、以及被标成 review（仅自己可见）的测试评论，先从平台撤回。
		if err := w.client.DeleteComment(ctx, o.AID, o.Rpid); err != nil {
			logger.Sugar.Warnw("[心灵] 删除测试评论失败", "rpid", o.Rpid, "error", err)
			continue
		}
		// 平台撤回成功后再删掉本地记录，避免"点清理只撤回、记录还留着"。
		if derr := w.store.DeleteBiliOutbox(o.ID); derr != nil {
			logger.Sugar.Warnw("[心灵] 删除测试评论本地记录失败", "id", o.ID, "error", derr)
			_ = w.store.UpdateBiliOutbox(o.ID, "deleted", o.Rpid, "")
		}
		deleted++
		time.Sleep(2 * time.Second) // 别连续打删除接口
	}
	return deleted, nil
}

// BiliMentionWhitelist 返回当前白名单，供 WebUI 编辑。
func (w *Watcher) BiliMentionWhitelist() []config.PsycheBiliMentionTarget {
	w.stateMu.Lock()
	defer w.stateMu.Unlock()
	out := make([]config.PsycheBiliMentionTarget, len(w.biliMentionWhitelist))
	copy(out, w.biliMentionWhitelist)
	return out
}

// SetBiliMentionWhitelist 更新内存里的白名单；配置热加载时会再同步一次。
func (w *Watcher) SetBiliMentionWhitelist(items []config.PsycheBiliMentionTarget) {
	w.stateMu.Lock()
	w.biliMentionWhitelist = append([]config.PsycheBiliMentionTarget(nil), items...)
	w.stateMu.Unlock()
}

// BiliOutbox 返回她发过的评论，供 WebUI 展示。
func (w *Watcher) BiliOutbox(status string, limit int) ([]BiliOutbox, error) {
	return w.store.BiliOutbox(status, limit, false)
}

// DeleteBiliOutbox 只删本地发送记录；平台上的评论仍由"清理测试评论"负责撤回。
func (w *Watcher) DeleteBiliOutbox(id int64) error {
	return w.store.DeleteBiliOutbox(id)
}
