package psyche

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
)

// 轮询间隔默认 10 分钟：通知不是即时聊天，太勤只会徒增风控风险。
const defaultBiliPollSec = 600

// biliLearnRequestRe 评论区/@ 里"要求她学习"的说法。
// 只对白名单里的人生效；普通路人说一句"学到了"不会触发深度看片，避免被刷。
var biliLearnRequestRe = regexp.MustCompile(`(学习|学会|总结|摘要|概括|整理|笔记|文档|教我|讲讲|科普|解读|拆解)`)

// shouldLearnFromBiliEvent 这条 @/回复是不是"叫她学习这个视频"。
// 只认可信的人、必须明确说出学习/总结类要求，
// 自主刷视频和为普通回复看片都不走这里。
func (w *Watcher) shouldLearnFromBiliEvent(ev *BiliEvent) bool {
	if ev == nil || strings.TrimSpace(ev.BVID) == "" {
		return false
	}
	content := strings.TrimSpace(ev.Content)
	if content == "" || !biliLearnRequestRe.MatchString(content) {
		return false
	}
	w.stateMu.Lock()
	enabled := w.learnNotes
	selfMid := w.biliSelfMid
	whitelist := append([]config.PsycheBiliMentionTarget(nil), w.biliMentionWhitelist...)
	w.stateMu.Unlock()
	if !enabled {
		return false
	}
	// 这个视频已经写过学习笔记：同一事件重试/别人重复要求时不再重复深度看片。
	if w.hasWatchNote(ev.BVID) {
		return false
	}
	// 不给自己触发（理论上消息中心不会出现她自己的 @/回复，防一手）。
	if selfMid > 0 && ev.ActorMid == selfMid {
		return false
	}
	return biliRequesterTrusted(ev.ActorMid, ev.ActorName, whitelist)
}

// hasWatchNote 这个 BVID 最近一次看片有没有留下学习笔记。
// 有就说明"学习"已经做过了，重试回复时只走回复，不再重复学习/写文件。
func (w *Watcher) hasWatchNote(bvid string) bool {
	if w.store == nil || strings.TrimSpace(bvid) == "" {
		return false
	}
	act, err := w.store.LastActForTarget("bilibili", bvid)
	if err != nil || act == nil || strings.TrimSpace(act.Result) == "" {
		return false
	}
	var payload struct {
		NotePath string `json:"note_path"`
	}
	if err := json.Unmarshal([]byte(act.Result), &payload); err != nil {
		return false
	}
	return strings.TrimSpace(payload.NotePath) != ""
}

// biliRequesterTrusted 只允许白名单里的人在评论区要求学习。
// 白名单没配时宁可不触发：深度看片 + 写文件比回一句话贵得多，不能被陌生人刷。
func biliRequesterTrusted(mid int64, name string, whitelist []config.PsycheBiliMentionTarget) bool {
	for _, m := range whitelist {
		if mid > 0 && strings.TrimSpace(m.Mid) != "" {
			if want, err := strconv.ParseInt(strings.TrimSpace(m.Mid), 10, 64); err == nil && want == mid {
				return true
			}
		}
		if name != "" && biliNameMatches(name, m.Name) {
			return true
		}
	}
	return false
}

// biliMsgfeedItem 通知里的 item；@ 和回复共用一套字段，缺失的按空处理。
type biliMsgfeedItem struct {
	Type               string `json:"type"`
	BusinessID         int64  `json:"business_id"` // 业务类型（视频=1），不是 aid
	SubjectID          int64  `json:"subject_id"`  // 视频 aid / 动态 id，才是评论接口的 oid
	RootID             int64  `json:"root_id"`     // 所在楼层的根评论
	SourceID           int64  `json:"source_id"`   // 触发通知的那条评论 rpid
	TargetID           int64  `json:"target_id"`   // 被回复的评论 rpid
	Title              string `json:"title"`
	URI                string `json:"uri"`
	NativeURI          string `json:"native_uri"`
	SourceContent      string `json:"source_content"`       // 对方这次说的话
	TargetReplyContent string `json:"target_reply_content"` // 对方回复的那条（通常是她的原评论）
}

// biliMsgfeedNotice 消息中心的一条通知（@ / 回复）。
type biliMsgfeedNotice struct {
	ID   int64 `json:"id"`
	User struct {
		Mid      int64  `json:"mid"`
		Uname    string `json:"uname"`
		Nickname string `json:"nickname"`
	} `json:"user"`
	Item          json.RawMessage `json:"item"`
	AtTime        int64           `json:"at_time"`
	ReplyTime     int64           `json:"reply_time"`
	BusinessID    int64           `json:"business_id"`
	SourceID      string          `json:"source_id"`
	SourceContent string          `json:"source_content"`
}

// StartBiliSocial 启动 B 站互动轮询。每轮自己检查开关和账号，
// 所以配置热更新（关掉/打开 social）不需要重启进程。
func (w *Watcher) StartBiliSocial() {
	w.biliSocialOnce.Do(func() {
		go func() {
			// 启动缓冲，别和主程序初始化抢资源。
			time.Sleep(15 * time.Second)
			for {
				w.pollBiliSocialOnce(context.Background())
				time.Sleep(time.Duration(w.biliPollInterval()) * time.Second)
			}
		}()
	})
}

func (w *Watcher) biliPollInterval() int {
	w.stateMu.Lock()
	min, max := w.biliPollMinSec, w.biliPollMaxSec
	w.stateMu.Unlock()
	if min < 60 {
		min = defaultBiliPollSec
	}
	if max <= min {
		max = min + 60
	}
	return min + rand.Intn(max-min+1)
}

func (w *Watcher) biliSocialOn() bool {
	w.stateMu.Lock()
	on := w.biliSocialEnabled
	w.stateMu.Unlock()
	return on
}

// VerifyBiliAccount 启动时查一次登录状态；失败只记日志，不影响看视频。
func (w *Watcher) VerifyBiliAccount(ctx context.Context) *BiliAccountInfo {
	if !w.client.HasAccount() {
		return &BiliAccountInfo{}
	}
	info, err := w.client.Nav(ctx)
	if err != nil {
		logger.Sugar.Warnw("[心灵] B 站账号检查失败", "error", err)
		return &BiliAccountInfo{}
	}
	if !info.IsLogin {
		logger.Sugar.Warnw("[心灵] B 站账号未登录，@/回复感知不会启动；请检查 SESSDATA 是否完整、是否过期")
		return info
	}
	logger.Sugar.Infow("[心灵] B 站账号已登录", "mid", info.Mid, "name", info.Name)
	w.stateMu.Lock()
	w.biliSelfMid = info.Mid
	w.stateMu.Unlock()
	return info
}

// BiliQRLoginStart 生成扫码登录二维码。
func (w *Watcher) BiliQRLoginStart(ctx context.Context) (*BiliQRLogin, error) {
	return w.client.QRLoginGenerate(ctx)
}

// BiliQRLoginPoll 轮询扫码结果；成功时把整段 cookie 写进内存账号。
func (w *Watcher) BiliQRLoginPoll(ctx context.Context, key string) (string, config.PsycheBilibiliAccountConfig, error) {
	status, cookies, err := w.client.QRLoginPoll(ctx, key)
	acc := config.PsycheBilibiliAccountConfig{}
	if err != nil || status != "success" {
		return status, acc, err
	}
	acc = config.PsycheBilibiliAccountConfig{
		SESSData:   cookies["SESSDATA"],
		BiliJct:    cookies["bili_jct"],
		Buvid3:     cookies["buvid3"],
		DedeUserID: cookies["DedeUserID"],
		Cookie:     w.client.CookieHeader(),
	}
	if strings.TrimSpace(acc.SESSData) == "" {
		return status, acc, fmt.Errorf("扫码成功但没拿到 SESSDATA")
	}
	w.client.SetAccount(acc)
	w.stateMu.Lock()
	w.cfg.Account = acc
	w.stateMu.Unlock()
	return status, acc, nil
}

// pollBiliSocialOnce 查一次未读；有未读才继续拉详情。
func (w *Watcher) pollBiliSocialOnce(parent context.Context) {
	if !w.Enabled() || !w.biliSocialOn() || !w.client.HasAccount() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()

	var unread struct {
		Code int `json:"code"`
		Data struct {
			At    int `json:"at"`
			Reply int `json:"reply"`
		} `json:"data"`
	}
	if err := w.client.getJSON(ctx,
		"https://api.bilibili.com/x/msgfeed/unread?build=0&mobi_app=web", &unread); err != nil {
		logger.Sugar.Debugw("[心灵] B 站未读查询失败", "error", err)
		return
	}
	if unread.Code != 0 {
		// 凭证失效通常也是 -101；只在 debug 里留痕，不刷 warn。
		logger.Sugar.Debugw("[心灵] B 站未读返回非 0", "code", unread.Code)
		return
	}
	if unread.Data.At > 0 {
		w.fetchBiliFeed(ctx, "at")
	}
	if unread.Data.Reply > 0 {
		w.fetchBiliFeed(ctx, "reply")
	}
	// 新入库的通知立刻交给回复循环；上次因为冷却没回成的也会在这里补上。
	w.handleNewBiliEvents()
}

// handleNewBiliEvents 处理轮询到但还没决定的 @/回复：
// 看完整线程和视频内容，带上人设与白名单，决定回不回。
func (w *Watcher) handleNewBiliEvents() {
	if w.biliResponder == nil || !w.biliSocialOn() || !w.client.HasAccount() {
		return
	}
	// 睡眠窗口里不处理回复；事件保持 new，睡醒后的下一轮再回。
	if w.biliSleeping() {
		return
	}
	events, err := w.store.BiliEvents("new", 3)
	if err != nil || len(events) == 0 {
		return
	}
	w.enrichBiliEvents(events)
	now := time.Now().Unix()
	for i := len(events) - 1; i >= 0; i-- {
		ev := &events[i]
		// 太久以前的通知不再回，避免翻旧账。
		if now-ev.EventTime > 7*24*3600 {
			_ = w.store.SetBiliEventStatus(ev.ID, "seen")
			continue
		}
		if !w.biliWriteAllowed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		videoDesc := ""
		// 普通 @/回复只是"看一遍好接话"；只有可信的人在评论区
		// 明确要求学习/总结/整理时，才走 WatchLearning（多抽一份 life/notes 笔记）。
		learnRequest := w.shouldLearnFromBiliEvent(ev)
		if ev.BVID != "" && (learnRequest || !ev.Watched) {
			var res *WatchResult
			var werr error
			if learnRequest {
				res, werr = w.WatchLearning(ctx, ev.BVID, false)
			} else {
				// @ 里的视频还没看过：先看一遍，拿到内容再回复；这次看片不触发评论、也不写笔记。
				res, werr = w.watchForReply(ctx, ev.BVID)
			}
			switch {
			case werr == nil && res != nil:
				ev.Watched = true
				if s := strings.TrimSpace(res.Summary.Summary); s != "" {
					line := s + "。当时的感受：" + res.Summary.Feeling
					limit := 120
					if learnRequest && len(res.Summary.KeyPoints) > 0 {
						line += " 要点：" + strings.Join(res.Summary.KeyPoints, "；")
						limit = 300
					}
					ev.WatchSummary = cleanText(line, limit)
				}
				videoDesc = cleanText(res.Video.Desc, 300)
				if learnRequest {
					logger.Sugar.Infow("[心灵] 评论区要求学习，已深度看片",
						"bvid", ev.BVID, "event", ev.ID, "note", res.NotePath, "subtitles", res.SubtitleLines)
				}
			case werr != nil:
				if learnRequest {
					// 学习是"在正常回复之外多做一件事"：学习看片失败也不能把回复卡掉，
					// 下面照常走线程读取 + BiliResponder 回复。
					logger.Sugar.Warnw("[心灵] 学习看片失败，回复照常走",
						"bvid", ev.BVID, "event", ev.ID, "error", werr)
					break
				}
				if errors.Is(werr, ErrAlreadyWatched) {
					// 理论上 enrich 已经能补到；这里再补一次，继续按"看过"回复。
					tmp := []BiliEvent{*ev}
					w.enrichBiliEvents(tmp)
					*ev = tmp[0]
					break
				}
				logger.Sugar.Warnw("[心灵] 回复前先看视频失败，这条先不回", "bvid", ev.BVID, "event", ev.ID, "error", werr)
				cancel()
				return
			}
		}
		if strings.TrimSpace(ev.ThreadText) == "" {
			if thread, terr := w.fetchBiliThread(ctx, ev); terr == nil && thread != "" {
				_ = w.store.UpdateBiliEventThread(ev.ID, thread)
				ev.ThreadText = thread
			} else if terr != nil {
				logger.Sugar.Debugw("[心灵] 回复前拉线程失败", "event", ev.ID, "error", terr)
			}
		}
		if videoDesc == "" && ev.BVID != "" {
			if info, verr := w.client.View(ctx, ev.BVID); verr == nil {
				videoDesc = info.Desc
			}
		}
		self, _ := w.store.Self()
		w.stateMu.Lock()
		whitelist := append([]config.PsycheBiliMentionTarget(nil), w.biliMentionWhitelist...)
		w.stateMu.Unlock()
		reply, atNames, tokens, err := w.biliResponder.Reply(ctx, *ev, videoDesc, self, whitelist)
		cancel()
		w.recordUsage("bili_reply", tokens)
		if err != nil {
			logger.Sugar.Warnw("[心灵] B 站回复决策失败", "event", ev.ID, "error", err)
			continue
		}
		reply = strings.TrimSpace(reply)
		if reply == "" {
			_ = w.store.SetBiliEventStatus(ev.ID, "seen")
			logger.Sugar.Infow("[心灵] B 站互动看过，这次不回", "event", ev.ID, "kind", ev.Kind)
			continue
		}
		var mentions []config.PsycheBiliMentionTarget
		if len(atNames) > 0 {
			resolved, rerr := w.resolveBiliMentions(atNames)
			if rerr != nil {
				logger.Sugar.Warnw("[心灵] 回复里的 @ 没对上白名单，先只回复", "event", ev.ID, "error", rerr)
			} else {
				mentions = resolved
			}
		}
		postCtx, postCancel := context.WithTimeout(context.Background(), 60*time.Second)
		err = w.replyBiliEvent(postCtx, ev, reply, mentions)
		postCancel()
		if err != nil {
			logger.Sugar.Warnw("[心灵] B 站回复失败",
				"event", ev.ID, "kind", ev.Kind, "bvid", ev.BVID,
				"title", cleanText(ev.VideoTitle, 30), "actor", ev.ActorName,
				"trigger", cleanText(ev.Content, 40), "reply", cleanText(reply, 60),
				"error", err)
			if biliCommentPermanent(err) {
				// 评论区关了 / 稿件不可见：重试多少次都一样，标记看过，别再空转烧模型。
				_ = w.store.SetBiliEventStatus(ev.ID, "seen")
				logger.Sugar.Infow("[心灵] 这条互动不再重试", "event", ev.ID, "bvid", ev.BVID)
			}
			continue
		}
	}
}

// fetchBiliFeed 拉 @ 或 回复 通知列表并入库。
func (w *Watcher) fetchBiliFeed(ctx context.Context, kind string) {
	feed := "at"
	if kind == "reply" {
		feed = "reply"
	}
	u := "https://api.bilibili.com/x/msgfeed/" + feed + "?build=0&mobi_app=web&platform=web&ps=20"
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Items []biliMsgfeedNotice `json:"items"`
		} `json:"data"`
	}
	if err := w.client.getJSON(ctx, u, &r); err != nil {
		logger.Sugar.Debugw("[心灵] 拉取 B 站通知失败", "kind", kind, "error", err)
		return
	}
	if r.Code != 0 {
		logger.Sugar.Debugw("[心灵] B 站通知返回非 0", "kind", kind, "code", r.Code)
		return
	}

	added := 0
	for i := range r.Data.Items {
		ev, ok := w.noticeToEvent(kind, &r.Data.Items[i])
		if !ok {
			continue
		}
		isNew, err := w.store.AddBiliEvent(ev)
		if err != nil {
			logger.Sugar.Warnw("[心灵] B 站互动入库失败", "error", err)
			continue
		}
		if isNew {
			added++
			// 立刻拉整条评论线程：不只让她看到"这一条"，而是按时间顺序看完整对话。
			if thread, terr := w.fetchBiliThread(ctx, &ev); terr == nil && thread != "" {
				if id := w.store.BiliEventIDBySource(kind, ev.SourceID); id > 0 {
					_ = w.store.UpdateBiliEventThread(id, thread)
				}
				w.store.UpdateBiliThreadByRoot(ev.AID, firstPositive(ev.RootRpid, ev.Rpid), thread)
			} else if terr != nil {
				logger.Sugar.Debugw("[心灵] 拉取评论线程失败", "error", terr)
			}
		}
	}
	if added > 0 {
		logger.Sugar.Infow("[心灵] 收到了新的 B 站互动", "kind", kind, "count", added)
		w.bumpCuriosity(0.03)
	}
}

// noticeToEvent 把一条通知整理成统一事件；拿不到关键内容就丢弃。
func (w *Watcher) noticeToEvent(kind string, n *biliMsgfeedNotice) (BiliEvent, bool) {
	ev := BiliEvent{
		Kind:      kind,
		SourceID:  n.ID,
		ActorMid:  n.User.Mid,
		ActorName: strings.TrimSpace(firstNonEmpty(n.User.Uname, n.User.Nickname)),
		EventTime: n.AtTime,
	}
	if kind == "reply" {
		ev.EventTime = n.ReplyTime
	}
	if ev.EventTime <= 0 {
		ev.EventTime = time.Now().Unix()
	}

	item, ok := decodeMsgfeedItem(n.Item)
	if !ok {
		return ev, false
	}
	if ev.ActorName == "" {
		ev.ActorName = "有人"
	}

	// 评论接口的 oid 是视频 aid：优先用通知里的 subject_id（business_id 只是业务类型 1，不能当 oid）。
	src := firstNonEmpty(item.URI, item.NativeURI, n.SourceID)
	if item.SubjectID > 1 {
		ev.AID = item.SubjectID
	} else {
		ev.AID = aidFromURI(src)
	}
	if bv, ok := ParseBVID(src); ok {
		ev.BVID = bv
	}
	if ev.AID > 0 {
		if info, derr := w.client.ViewByAID(context.Background(), ev.AID); derr == nil {
			if ev.BVID == "" {
				ev.BVID = info.BVID
			}
			ev.VideoTitle = cleanText(info.Title, 60)
		}
	}
	if ev.AID <= 0 && ev.BVID != "" {
		if info, derr := w.client.View(context.Background(), ev.BVID); derr == nil {
			ev.AID = info.AID
			ev.VideoTitle = cleanText(info.Title, 60)
		}
	}
	if ev.AID <= 0 {
		// 实在没有 subject_id / BV 才退回 business_id，但要跳过 1 这类业务类型值。
		for _, cand := range []int64{item.BusinessID, n.BusinessID} {
			if cand <= 1 {
				continue
			}
			if info, derr := w.client.ViewByAID(context.Background(), cand); derr == nil {
				ev.AID = info.AID
				ev.BVID = info.BVID
				ev.VideoTitle = cleanText(info.Title, 60)
				break
			}
		}
	}

	if kind == "at" {
		ev.Content = cleanText(item.SourceContent, 200)
		if ev.Content == "" {
			ev.Content = cleanText(n.SourceContent, 200)
		}
	} else {
		// 回复通知：source_content 是对方回她的话，target_reply_content 是她的原评论。
		ev.Content = cleanText(firstNonEmpty(item.SourceContent, n.SourceContent), 200)
		ev.MyComment = cleanText(item.TargetReplyContent, 200)
	}
	ev.Rpid = item.SourceID
	ev.RootRpid = item.RootID

	// 标题兜底：view 没拿到就用通知里的 title。
	if ev.VideoTitle == "" {
		ev.VideoTitle = cleanText(item.Title, 60)
	}
	if ev.VideoTitle == "" {
		ev.VideoTitle = "一个视频"
	}

	if ev.Content == "" && ev.Rpid <= 0 {
		return ev, false
	}
	return ev, true
}

// decodeMsgfeedItem 兼容 item 是对象、JSON 字符串两种形态。
func decodeMsgfeedItem(raw json.RawMessage) (biliMsgfeedItem, bool) {
	var item biliMsgfeedItem
	if len(raw) == 0 {
		return item, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "\"") {
		var inner string
		if err := json.Unmarshal(raw, &inner); err == nil {
			trimmed = strings.TrimSpace(inner)
		}
	}
	if !strings.HasPrefix(trimmed, "{") {
		return item, false
	}
	if err := json.Unmarshal([]byte(trimmed), &item); err != nil {
		return item, false
	}
	return item, true
}

var aidInURIPattern = regexp.MustCompile(`(?:video|aid)/(\d+)`)

func aidFromURI(s string) int64 {
	if m := aidInURIPattern.FindStringSubmatch(s); len(m) == 2 {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return id
		}
	}
	return 0
}

func firstPositive(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// BiliEvents 返回 B 站互动列表，供 WebUI 查看。
func (w *Watcher) BiliEvents(status string, limit int) ([]BiliEvent, error) {
	list, err := w.store.BiliEvents(status, limit)
	if err != nil {
		return nil, err
	}
	w.enrichBiliEvents(list)
	return list, nil
}

// enrichBiliEvents 给事件补上"这个视频我看过没有、当时记了什么"。
// 目的不是提醒她别重复看，而是让她在决定回不回时有内容依据。
func (w *Watcher) enrichBiliEvents(events []BiliEvent) {
	for i := range events {
		if strings.TrimSpace(events[i].BVID) == "" {
			continue
		}
		act, err := w.store.LastActForTarget("bilibili", events[i].BVID)
		if err != nil || act == nil {
			continue
		}
		events[i].Watched = true
		events[i].WatchSummary = watchSummaryFromAct(act)
	}
}

func watchSummaryFromAct(act *Act) string {
	if act == nil {
		return ""
	}
	var payload struct {
		Summary struct {
			Summary   string   `json:"summary"`
			Feeling   string   `json:"feeling"`
			KeyPoints []string `json:"key_points"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(act.Result), &payload); err == nil {
		var parts []string
		if s := strings.TrimSpace(payload.Summary.Summary); s != "" {
			parts = append(parts, s)
		}
		if len(payload.Summary.KeyPoints) > 0 {
			parts = append(parts, strings.Join(payload.Summary.KeyPoints, "；"))
		}
		if f := strings.TrimSpace(payload.Summary.Feeling); f != "" {
			parts = append(parts, "当时的感受："+f)
		}
		if len(parts) > 0 {
			return cleanText(strings.Join(parts, "。"), 100)
		}
	}
	return cleanText(act.Note, 100)
}

type biliReplyNode struct {
	Rpid     int64 `json:"rpid"`
	RootID   int64 `json:"root_id"`
	ParentID int64 `json:"parent_id"`
	CTime    int64 `json:"ctime"`
	Member   struct {
		Mid   int64  `json:"mid"`
		Uname string `json:"uname"`
	} `json:"member"`
	Content struct {
		Message string `json:"message"`
	} `json:"content"`
}

// fetchBiliThread 拉整层评论（根评论 + 所有回复），按时间正序压成几行。
func (w *Watcher) fetchBiliThread(ctx context.Context, ev *BiliEvent) (string, error) {
	root := firstPositive(ev.RootRpid, ev.Rpid)
	if ev.AID <= 0 || root <= 0 {
		return "", nil
	}
	u := "https://api.bilibili.com/x/v2/reply/reply?oid=" + strconv.FormatInt(ev.AID, 10) +
		"&root=" + strconv.FormatInt(root, 10) + "&type=1&ps=20&pn=1"
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Root    *biliReplyNode  `json:"root"`
			Replies []biliReplyNode `json:"replies"`
		} `json:"data"`
	}
	if err := w.client.getJSON(ctx, u, &r); err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("B 站评论线程返回 %d: %s", r.Code, r.Msg)
	}

	nodes := make([]biliReplyNode, 0, len(r.Data.Replies)+1)
	if r.Data.Root != nil {
		nodes = append(nodes, *r.Data.Root)
	}
	nodes = append(nodes, r.Data.Replies...)

	w.stateMu.Lock()
	selfMid := w.biliSelfMid
	w.stateMu.Unlock()
	return formatBiliThread(nodes, selfMid), nil
}

// formatBiliThread 按时间正序把根评论和回复压成几行，自己发的标"（我）"。
func formatBiliThread(nodes []biliReplyNode, selfMid int64) string {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].CTime == nodes[j].CTime {
			return nodes[i].Rpid < nodes[j].Rpid
		}
		return nodes[i].CTime < nodes[j].CTime
	})

	var lines []string
	seen := map[int64]bool{}
	total := 0
	for _, n := range nodes {
		if n.Rpid > 0 && seen[n.Rpid] {
			continue
		}
		seen[n.Rpid] = true
		name := strings.TrimSpace(n.Member.Uname)
		if name == "" {
			name = "有人"
		}
		if selfMid > 0 && n.Member.Mid == selfMid {
			name += "（我）"
		}
		text := cleanText(n.Content.Message, 120)
		if text == "" {
			continue
		}
		line := name + "：" + text
		if n.CTime > 0 {
			line = time.Unix(n.CTime, 0).Format("01-02 15:04") + " " + line
		}
		if total+len([]rune(line)) > 1000 {
			break
		}
		total += len([]rune(line))
		lines = append(lines, line)
		if len(lines) >= 15 {
			break
		}
	}
	return strings.Join(lines, "\n")
}
