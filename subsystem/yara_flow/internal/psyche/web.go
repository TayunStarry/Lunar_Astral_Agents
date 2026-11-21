package psyche

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"YaraFlow/internal/forum"
	"YaraFlow/internal/logger"
)

var webURLRe = regexp.MustCompile(`https?://[^\s<>"'，。；;）)】\]]+`)

// 直接媒体/压缩包链接不当成"网页"来读，避免把二进制内容塞给总结模型。
var blockedWebExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true,
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".flv": true, ".webm": true,
	".mp3": true, ".flac": true, ".wav": true, ".m4a": true, ".ogg": true,
	".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true,
	".exe": true, ".msi": true, ".apk": true, ".bat": true, ".ps1": true, ".lnk": true,
	".pdf": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
}

// firstWebURL 从一段文本里找出第一个可以安全阅读的 http(s) 链接。
func firstWebURL(text string) string {
	for _, m := range webURLRe.FindAllString(text, -1) {
		u := strings.TrimRight(m, ".,;:!?")
		if isSafeWebURL(u) && !looksLikeDownloadURL(u) {
			return u
		}
	}
	return ""
}

// firstPublicURL 找第一个公网 http(s) 链接，不区分网页还是文件下载。
func firstPublicURL(text string) string {
	for _, m := range webURLRe.FindAllString(text, -1) {
		u := strings.TrimRight(m, ".,;:!?")
		if isPublicHTTPURL(u) {
			return u
		}
	}
	return ""
}

// isFileCandidateURL 判断这个链接是不是"要下载下来看的东西"，而不是能直接读的网页。
// 需要登录/提取码的网盘和群文件不算：裸 curl 下不了，放进待看只会反复失败。
func isFileCandidateURL(raw string) bool {
	if isLoginWallURL(raw) {
		return false
	}
	if looksLikeDownloadURL(raw) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return blockedWebExts[strings.ToLower(path.Ext(u.Path))]
}

// 文件分享/网盘/直链接口：这些地址打开就是登录页或需要提取码，不是能读的网页，裸 curl 也下不了。
var loginWallHosts = []string{
	"gzc-download.ftn.qq.com", "pan.baidu.com", "share.weiyun.com", "cloud.189.cn",
	"drive.google.com", "mega.nz", "aliyundrive.com", "www.aliyundrive.com", "115.com", "lanzou",
}

// isLoginWallURL 判断链接是不是必须登录/提取码才能拿到的文件分享地址。
func isLoginWallURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range loginWallHosts {
		if strings.Contains(host, h) {
			return true
		}
	}
	return false
}

// looksLikeDownloadURL 判断链接是不是"文件下载/网盘分享"，避免把它当网页读成乱码。
func looksLikeDownloadURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return true
	}
	if isLoginWallURL(raw) {
		return true
	}
	q := strings.ToLower(u.RawQuery)
	if strings.Contains(q, "fname=") || strings.Contains(q, "filename=") {
		return true
	}
	p := strings.ToLower(u.Path)
	return strings.Contains(p, "/download") || strings.Contains(p, "ftn_handler")
}

// isSafeWebURL 只允许公开 http/https 网页：拒绝本地地址、内网 IP 和二进制资源。
func isSafeWebURL(raw string) bool {
	if !isPublicHTTPURL(raw) {
		return false
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	return !blockedWebExts[strings.ToLower(path.Ext(u.Path))]
}

// isPublicHTTPURL 校验协议与主机：必须是 http/https，且解析后的地址是公网。
// M3：主机名要做 DNS 解析并逐地址校验（字面 IP 只覆盖直接写 IP 的情况；
// 只看字符串挡不住"解析到 127.0.0.1/内网"的域名）。任一解析结果是内网/回环就拒绝。
func isPublicHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return isPublicIP(ip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if !isPublicIP(a.IP) {
			return false
		}
	}
	return true
}

// isPublicIP 判断一个地址是否是公网可访问地址（排除回环、私网、链路本地、组播、未指定等）。
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		// 100.64.0.0/10 运营商级 NAT、192.0.0.0/24 特殊用途段。
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return false
		}
		if ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0 {
			return false
		}
	}
	return true
}

// webTitleFromText 网页正文第一行通常是标题；没有就用域名。
func webTitleFromText(rawURL, text string) string {
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || suspiciousText(line) {
			continue
		}
		return cleanText(line, 60)
	}
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return rawURL
}

// suspiciousText 判断文本是否像乱码：含替换字符，或拉丁扩展字母占比过高（GBK 被当 Latin-1 解码的典型特征）。
func suspiciousText(s string) bool {
	if strings.ContainsRune(s, utf8.RuneError) {
		return true
	}
	letters, latin1 := 0, 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		if r >= 0xa0 && r <= 0xff {
			latin1++
		}
	}
	return letters > 0 && latin1*5 > letters
}

// ActivityOutcome 一次待看活动的统一结果（B 站 / 网页都走这里）。
type ActivityOutcome struct {
	Kind   string        `json:"kind"`
	Watch  *WatchResult  `json:"watch,omitempty"`
	Web    *WebResult    `json:"web,omitempty"`
	Search *SearchResult `json:"search,omitempty"`
	File   *LifeTask     `json:"file,omitempty"`
	Music  *MusicResult  `json:"music,omitempty"`
}

// SearchWeb 自己上网查一个话题：搜索结果交给总结模型写成"查到了什么"。
func (w *Watcher) SearchWeb(ctx context.Context, query string) (*SearchResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	w.stateMu.Lock()
	searcher := w.webSearcher
	w.stateMu.Unlock()
	if searcher == nil {
		return nil, fmt.Errorf("联网搜索未启用")
	}

	query = cleanSearchQuery(query)
	if query == "" {
		return nil, fmt.Errorf("搜索词不合法")
	}

	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return nil, ErrBusy
	}
	w.busy = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.busy = false
		w.mu.Unlock()
	}()

	start := time.Now()
	if err := w.store.BeginActivity("web_search", query, 0); err != nil {
		return nil, err
	}
	w.addThought("activity_start", fmt.Sprintf("查查「%s」。", query))

	results, err := searcher(ctx, query)
	if err == nil && strings.TrimSpace(results) == "" {
		err = fmt.Errorf("什么都没搜到")
	}
	if err != nil {
		_ = w.store.FailActivity(err.Error())
		_, _ = w.insertAct(Act{
			Activity: "web_search", Target: query, Title: "搜索：" + query, OK: false,
			Error: err.Error(), DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	sum, tokens, sumErr := w.sum.SummarizeSearch(ctx, query, results)
	if sum == nil {
		sum = webFallbackSummary(results)
	}
	if sumErr != nil {
		logger.Sugar.Warnw("[心灵] 搜索总结失败，使用回退文案", "query", query, "error", sumErr)
	}

	_ = w.store.FinishActivity("web_search", query, sum.Summary, sum.Feeling)
	w.applyWatchSatisfaction()

	note := strings.TrimSpace(sum.Feeling)
	if note == "" {
		note = cleanText(sum.Summary, 40)
	}
	w.addThought("activity_done", fmt.Sprintf("「%s」查完了，%s", query, note))

	duration := time.Since(start).Milliseconds()
	result := &SearchResult{
		Query:      query,
		Summary:    sum.Summary,
		Feeling:    sum.Feeling,
		Tags:       sum.Tags,
		KeyPoints:  sum.KeyPoints,
		Tokens:     tokens,
		DurationMS: duration,
		FinishedAt: nowUnix(),
	}
	payload, _ := json.Marshal(map[string]any{
		"title":      "搜索：" + query,
		"url":        "",
		"summary":    sum.Summary,
		"key_points": sum.KeyPoints,
		"feeling":    sum.Feeling,
		"tags":       sum.Tags,
		"query":      query,
	})
	actID, _ := w.insertAct(Act{
		Activity:   "web_search",
		Target:     query,
		Title:      "搜索：" + query,
		Result:     string(payload),
		Note:       sum.Feeling,
		OK:         sumErr == nil,
		Tokens:     tokens,
		DurationMS: duration,
		Error:      errString(sumErr),
	})
	if sumErr == nil {
		go storeActivityEpisode("web_search", "搜索："+query, sum.Summary, sum.Feeling, time.Now(), activityRef(actID))
	}
	return result, nil
}

// wishStatusLabel 把愿望状态换成念头里能读懂的中文。
func wishStatusLabel(status string) string {
	switch status {
	case "paused":
		return "暂停"
	case "done":
		return "完成"
	case "dropped":
		return "放弃"
	default:
		return status
	}
}

// activityLabel 把失败冷却键换成给念头用的中文名。
func activityLabel(kind string) string {
	switch kind {
	case "file":
		return "写文件/办公任务"
	case "bilibili":
		return "看 B 站"
	case "web_search":
		return "上网搜索"
	case "web":
		return "读网页"
	case "forum":
		return "逛论坛"
	case "bilibili_social":
		return "B 站回复"
	case "music":
		return "听歌"
	default:
		return kind
	}
}

// executeThinkAction 执行她在思考里自己选的动作。所有开关与配额在这里再核一遍。
func (w *Watcher) executeThinkAction(a *ThinkAction, manual bool) {
	w.executeThinkActionWith(a, manual, "", nil)
}

// existingSandboxFile 判断相对路径在她的家目录里是不是一个已经存在的文件。
func (w *Watcher) existingSandboxFile(rel string) bool {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return false
	}
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if box == nil {
		return false
	}
	p, err := box.Resolve(rel)
	if err != nil {
		return false
	}
	info, serr := os.Stat(p)
	return serr == nil && !info.IsDir()
}

// executeThinkActionWith 是带来源与成功回调的执行入口。
// sourceGroup 只在本地聊天触发时带 local:<session>，办公任务结果据此回投；
// onSuccess 只在动作真的执行成功后调用，用来提交愿望进度，避免"还没做就记成做了"。
func (w *Watcher) executeThinkActionWith(a *ThinkAction, manual bool, sourceGroup string, onSuccess func()) (blockedReason string) {
	blocked, _ := w.executeThinkActionWithResult(a, manual, sourceGroup, onSuccess)
	return blocked
}

// executeThinkActionWithResult 与 executeThinkActionWith 相同，但把"这次到底成没成"带回来，
// 供统一结果卡使用；内部失败（例如看片请求失败）不会再被记成成功。
func (w *Watcher) executeThinkActionWithResult(a *ThinkAction, manual bool, sourceGroup string, onSuccess func()) (blockedReason string, ok bool) {
	if a == nil || !w.Enabled() {
		return
	}
	// 本轮被拦的具体原因要能带回 ThinkResult；日志/念头仍然照旧写。
	block := func(reason string) {
		blockedReason = reason
		w.noteActionBlocked(reason)
	}
	succeed := func() {
		ok = true
		w.clearLastBlocked()
		if onSuccess != nil {
			onSuccess()
		}
	}
	// 双保险：思考链路之外的调用也不能在精力见底时硬撑着做事。
	if a.Type != "rest" && a.Type != "none" {
		if st := w.store.Current(); st.Energy < exhaustedEnergy {
			logger.Sugar.Infow("[心灵] 精力见底，取消动作改成休息", "wanted", a.Type, "energy", st.Energy)
			blockedReason = "精力见底，改成休息"
			w.applyRestSatisfaction()
			return
		}
		// 今日额度用完：不再发起任何花钱的动作（休息不花 token，仍然放行）。
		if w.budgetDormant() {
			block(fmt.Sprintf("今天的 token 额度用完了，「%s」这次没做。", activityLabel(actionActivity(a.Type))))
			return
		}
		// 同一个动作连续失败：按 1h/2h/4h 退避，避免一整天反复撞同一堵墙。
		if kind := actionBlockedKind(a); kind != "" {
			if left, blocked := w.blockedByFailures(kind, time.Now()); blocked {
				logger.Sugar.Infow("[心灵] 连续失败，先退避一会儿",
					"activity", kind, "left", left.Round(time.Minute).String(), "manual", manual)
				w.addThought("activity_blocked", fmt.Sprintf("%s还在失败冷却里，剩 %s；这次先别选它。",
					activityLabel(kind), left.Round(time.Minute)))
				// 只有自动唤醒需要把下一次自主计时推后；手动触发不能顺手改自动节奏。
				if !manual {
					w.deferAutoWatch(left)
				}
				return
			}
		}
	}
	// 真听/真看要额外拉媒体 + 全模态推理，给 5 分钟；普通动作也够用。
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	caps := w.thinkCaps()
	switch a.Type {
	case "bilibili":
		if !caps.Bilibili {
			block("看 B 站的能力没开，这次没看。")
			return
		}
		if a.Mode == "specified" && strings.TrimSpace(a.Target) != "" {
			target := w.resolveWatchTarget(a.Target)
			if _, err := w.WatchAuto(ctx, target, false); err == nil {
				w.markStimulusRead(target)
				succeed()
				return
			} else if errors.Is(err, ErrAlreadyWatched) {
				// 最近已经看过：也算"看过了"，同样要从待看里移出，别再反复挑到它。
				w.markStimulusRead(target)
				logger.Sugar.Debugw("[心灵] 指定视频最近看过，改去随便看看", "target", target)
			} else {
				logger.Sugar.Warnw("[心灵] 想想看指定视频但失败了", "target", target, "error", err)
			}
		}
		if a.Mode == "search" {
			q := strings.TrimSpace(a.Query)
			if q == "" {
				q = strings.TrimSpace(a.Target)
			}
			if q != "" {
				if info, err := w.SearchBilibili(ctx, q); err == nil {
					if _, err := w.WatchAuto(ctx, info.BVID, false); err == nil {
						succeed()
						return
					}
				} else {
					logger.Sugar.Warnw("[心灵] 搜 B 站视频列表失败，回退推荐", "query", q, "error", err)
				}
			}
		}
		if _, err := w.WatchAuto(ctx, "", true); err != nil {
			logger.Sugar.Warnw("[心灵] 自主看视频失败", "error", err)
		} else {
			succeed()
		}

	case "music":
		w.stateMu.Lock()
		musicOn := w.musicOn
		w.stateMu.Unlock()
		if !caps.Music || !musicOn {
			block("听歌的能力没开，这次没听。")
			return
		}
		target := strings.TrimSpace(a.Target)
		if target == "" {
			target = strings.TrimSpace(a.Query)
		}
		random := a.Mode == "random" || target == ""
		if _, err := w.ListenMusicAuto(ctx, target, random); err != nil {
			if errors.Is(err, ErrAlreadyListened) || errors.Is(err, ErrBusy) {
				logger.Sugar.Debugw("[心灵] 这首歌最近听过，改听别的", "target", target)
			} else {
				logger.Sugar.Warnw("[心灵] 自主听歌失败", "target", target, "error", err)
			}
		} else {
			succeed()
		}

	case "forum":
		if !caps.Forum {
			block("逛论坛的能力没开，这次没去。")
			return
		}
		// 有论坛智能体时，forum 不再只是“翻一眼新话题”，而是把自然语言指令
		// 交给子智能体自己决定看/回/发；没有智能体才退回只读浏览。
		w.stateMu.Lock()
		forumAgent := w.forumAgent
		w.stateMu.Unlock()
		if forumAgent != nil && forumAgent.Available() {
			instruction := strings.TrimSpace(a.Query)
			if instruction == "" {
				instruction = strings.TrimSpace(a.Target)
			}
			if _, err := w.runForumAgent(ctx, instruction, sourceGroup); err != nil {
				logger.Sugar.Warnw("[心灵] 论坛智能体执行失败，退回只读浏览", "error", err)
				// 子智能体不可用时至少还能看看新话题，不让 forum 动作整个失效。
				if _, berr := w.BrowseForum(ctx); berr != nil {
					logger.Sugar.Debugw("[心灵] 退回只读浏览也没去成", "error", berr)
				} else {
					succeed()
				}
			} else {
				succeed()
			}
			return
		}
		if _, err := w.BrowseForum(ctx); err != nil {
			var backoff *forum.BrowseBackoffError
			if errors.Is(err, ErrBusy) {
				logger.Sugar.Debugw("[心灵] 正在忙，论坛这次先不去", "error", err)
			} else if errors.As(err, &backoff) {
				logger.Sugar.Debugw("[心灵] 论坛节奏未到，这次先不去", "retry_in", backoff.RetryIn.String())
			} else {
				logger.Sugar.Warnw("[心灵] 自主去论坛失败", "error", err)
			}
		} else {
			succeed()
		}

	case "rest":
		w.applyRestSatisfaction()
		succeed()

	case "web_search":
		w.stateMu.Lock()
		webEnabled := w.webEnabled
		w.stateMu.Unlock()
		if !caps.Web || !webEnabled {
			block("上网搜索的能力没开，这次没搜。")
			return
		}
		q := strings.TrimSpace(a.Query)
		if q == "" {
			q = strings.TrimSpace(a.Target)
		}
		if q == "" {
			q = w.pickSearchTopic()
		}
		if q == "" {
			block("想搜索但没有给出关键词，这次没搜。")
			return
		}
		if _, err := w.SearchWeb(ctx, q); err != nil {
			logger.Sugar.Warnw("[心灵] 自主搜索失败", "query", q, "error", err)
		} else {
			succeed()
		}

	case "task":
		if !caps.Files {
			block("写文件的能力没开，这次没派任务。")
			return
		}
		goal := strings.TrimSpace(a.Query)
		if goal == "" {
			goal = strings.TrimSpace(a.Why)
		}
		if goal == "" {
			block("想动手但没写清楚要做什么，这次没派任务。")
			return
		}
		// 愿望的推进只由推进器负责；思考里的 task 只做一次性小事，不挂愿望。
		// 链接只在这次真的要读/下载它时才带进工单；不再去待看池里"兜底抓第一条"。
		target := ""
		if u := strings.TrimSpace(a.Target); u != "" {
			if isSafeWebURL(u) {
				target = u
			} else if w.lifeSandbox != nil {
				if p, err := w.lifeSandbox.Resolve(u); err == nil {
					if info, serr := os.Stat(p); serr == nil && !info.IsDir() {
						// 本地已有文件：算只读输入，不当下载目标。
						a.Inputs = append(a.Inputs, u)
					}
				}
			}
		}
		// 模型在思考里往往只写"文件叫什么"（例如 004-核心的真相.md），
		// 群文件真正能下载的是待看池里那条链接。按文件名回查补进工单，
		// 执行时再由 refreshFileURL 用 file_id 换新鲜直链。
		referenceName := ""
		if target == "" {
			target, referenceName = w.resolveTaskLinkedFile(a.Target, goal)
		}
		brief := TaskBrief{
			Objective:     goal,
			Why:           strings.TrimSpace(a.Why),
			Deliverable:   strings.TrimSpace(a.Deliverable),
			Inputs:        a.Inputs,
			ReferenceURL:  target,
			ReferenceName: referenceName,
			DoneWhen:      a.DoneWhen,
		}
		// 心灵可以只给需求：没说交付到哪，就交给办公先做只读规划再定文件。
		// 默认 auto：是不是项目、要不要续做，由规划阶段看需求决定，不靠关键词猜。
		switch strings.ToLower(strings.TrimSpace(a.Mode)) {
		case TaskModeAuto, TaskModeWrite, TaskModeRead, TaskModeProject:
			brief.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
		default:
			if target != "" {
				brief.Mode = TaskModeResearch
			} else {
				brief.Mode = TaskModeAuto
			}
		}
		// 她看不到项目里到底有什么，猜出来的路径不能当硬交付：不存在就丢掉，交回规划，
		// 让办公先勘察再定文件。已经存在的文件才保留，那是"接着改这一个"。
		if brief.Deliverable != "" && !w.existingSandboxFile(brief.Deliverable) {
			brief.Deliverable = ""
			if brief.Mode == TaskModeWrite {
				brief.Mode = TaskModeAuto
			}
		}
		if brief.Mode == TaskModeWrite && brief.Deliverable != "" {
			d := normalizeDeliverablePath(brief.Deliverable)
			if !strings.HasPrefix(d, dirLifeNotes+"/") && !strings.HasPrefix(d, dirLifeProjects+"/") {
				block("想写东西但落点不在 life/notes 或 life/projects，这次没写。")
				return
			}
		}
		// 验收标准不再要求模型先写：她看不到项目，写出来的多半是空话。
		// 这里按模式给一条可核对的默认值，规划阶段产出的 done_when 会覆盖它。
		if len(brief.DoneWhen) == 0 {
			brief.DoneWhen = defaultDoneWhen(brief.Mode)
		}
		// 来源群只认调用方显式带进来的（本地聊天是 local:<session>，真实群触发是群号）。
		// 绝不能用待看链接所在群去猜：那只是“在哪儿看到过”，不是“谁委托的”，
		// 拿去发消息就是串群（#139 跑到养猪场群连发催人消息就是这么来的）。
		groupID := w.taskSourceGroup(sourceGroup)
		if _, err := w.EnqueueTask(TaskSpec{
			Origin:      TaskOriginPsyche,
			SourceGroup: groupID,
			Goal:        goal,
			Target:      target,
			Brief:       brief,
			Budget:      w.officeTaskBudget(),
			// 手动入口不再绕过任务去重/冷却/done_when：所有心灵派发的任务都按自主任务校验。
			Auto: true,
		}); err != nil {
			logger.Sugar.Warnw("[心灵] 办公任务入队失败", "target", target, "error", err)
			// 入队失败（缺 done_when、重复任务、冷却未过）也要写回，否则下一轮思考
			// 完全不知道这次没派出去，只会照着同一句话再想一遍。
			block("这次没能派出去：" + firstLine(err.Error()) + "。换个更具体的做法，或先等冷却。")
		} else {
			// 任务成功入队就算这一步成了；真正做完由任务结果卡负责。
			ok = true
		}

	case "web_read":
		w.stateMu.Lock()
		webEnabled := w.webEnabled
		w.stateMu.Unlock()
		if !caps.Web || !webEnabled {
			block("读网页的能力没开，这次没读。")
			return
		}
		target := strings.TrimSpace(a.Target)
		if target != "" && (!isSafeWebURL(target) || looksLikeDownloadURL(target)) {
			// 模型给的不是可读链接（可能只写了标题，或其实是个下载直链），回到待看池里找。
			target = ""
		}
		if target == "" {
			if list, err := w.store.Stimuli("pending", 5); err == nil {
				if s := matchStimulus(list, a.Target); s != nil && s.Kind == "web_link" && s.URL != "" {
					target = s.URL
				}
				for _, s := range list {
					if target != "" {
						break
					}
					if s.Kind == "web_link" && s.URL != "" {
						target = s.URL
					}
				}
			}
		}
		if target == "" {
			block("想读网页但没有能读的链接，这次没读。")
			return
		}
		if _, err := w.ReadWeb(ctx, target); err != nil {
			logger.Sugar.Warnw("[心灵] 自主读网页失败", "url", target, "error", err)
		} else {
			w.markStimulusRead(target)
			succeed()
		}
	}
	return
}

// markStimulusRead 她真的读了/看了这条链接：把对应待看标成 opened，
// 免得同一条链接一直躺在"还没看的"里被反复打开（yuebai.yoga 一天被读了 4 次）。
func (w *Watcher) markStimulusRead(target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	list, err := w.store.Stimuli("pending", 30)
	if err != nil {
		return
	}
	moved := 0
	for _, s := range list {
		hit := s.URL == target || (s.RefID != "" && s.RefID == target)
		// B 站待看存的是完整链接，模型给的常是 BV 号：按包含匹配。
		if !hit && bvIDRe.MatchString(target) && strings.Contains(s.URL, target) {
			hit = true
		}
		if !hit {
			continue
		}
		if err := w.store.SetStimulusStatus(s.ID, "opened"); err == nil {
			moved++
		}
	}
	if moved > 0 {
		logger.Sugar.Infow("[心灵] 看过的链接已从待看移出", "target", cleanText(target, 60), "count", moved)
	}
}

var bvIDRe = regexp.MustCompile(`BV[0-9A-Za-z]{10}`)

// resolveWatchTarget 把模型给的目标换成真正能解析的链接。
// 待看行里只给标题时，模型会把"谁发的：标题"整段抄进 target，这里按内容回查待看队列。
func (w *Watcher) resolveWatchTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if bv, ok := ParseBVID(target); ok {
		return bv
	}
	if b23Re.MatchString(target) || strings.Contains(target, "bilibili.com") {
		return target
	}
	list, err := w.store.Stimuli("pending", 20)
	if err != nil {
		return target
	}
	if s := matchStimulus(list, target); s != nil && s.Kind == "bilibili_link" && strings.TrimSpace(s.URL) != "" {
		logger.Sugar.Infow("[心灵] 用待看里的链接替换观看目标",
			"target", cleanText(target, 60), "url", s.URL)
		return s.URL
	}
	return target
}

// resolveTaskLinkedFile 把工单里的"文件名/标题"回查待看池，补上可下载的链接。
// 群文件消息里 NapCat 给的是会过期的直链，模型在思考里只写文件名；
// 不补这一步，办公拿到的工单里只有"004-核心的真相.md"几个字，根本没有 URL 可下。
func (w *Watcher) resolveTaskLinkedFile(target, goal string) (url, name string) {
	list, err := w.store.Stimuli("pending", 30)
	if err != nil {
		return "", ""
	}
	probes := []string{strings.TrimSpace(target), strings.TrimSpace(goal)}
	// 先按 URL / RefID / 待看标题整体匹配（模型可能直接抄了待看那一行）。
	for _, p := range probes {
		if p == "" {
			continue
		}
		if s := matchStimulus(list, p); s != nil &&
			(s.Kind == "file_link" || s.Kind == "web_link") &&
			strings.TrimSpace(s.URL) != "" {
			logger.Sugar.Infow("[心灵] 工单目标匹配到待看链接",
				"target", cleanText(p, 60), "kind", s.Kind)
			if s.Kind == "file_link" {
				name = stimulusFileName(*s)
			}
			return s.URL, name
		}
	}
	// 再按文件名匹配："钛宇星光阁发了文件：004-核心的真相.md" vs 目标里只写文件名。
	for _, s := range list {
		if s.Kind != "file_link" || strings.TrimSpace(s.URL) == "" {
			continue
		}
		name := stimulusFileName(s)
		if len([]rune(name)) < 3 {
			continue
		}
		for _, p := range probes {
			if fileNameMentioned(name, p) {
				logger.Sugar.Infow("[心灵] 工单文件名匹配到群文件", "name", cleanText(name, 60))
				return s.URL, name
			}
		}
	}
	return "", ""
}

// fileNameMentioned 判断目标/需求里是否提到了这个文件名。
// 模型常把 "Escape From Tarkov 2026.11.16 - 22.35.03.09.mp4" 说成
// "关于 Escape From Tarkov 的文件"，所以整名匹配不上时，再按前几个
// 有辨识度的词兜底（全都要出现，避免把无关文件配进来）。
func fileNameMentioned(name, text string) bool {
	name = strings.TrimSpace(name)
	text = strings.TrimSpace(text)
	if name == "" || text == "" {
		return false
	}
	if strings.Contains(text, name) {
		return true
	}
	base := strings.TrimSuffix(name, path.Ext(name))
	if base != "" && base != name && strings.Contains(text, base) {
		return true
	}
	var words []string
	for _, w := range strings.FieldsFunc(base, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) < 4 || isAllDigits(w) {
			continue
		}
		words = append(words, w)
		if len(words) == 3 {
			break
		}
	}
	if len(words) < 2 {
		return false
	}
	lower := strings.ToLower(text)
	for _, w := range words {
		if !strings.Contains(lower, strings.ToLower(w)) {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// stimulusFileName 从"某人发了文件：004-核心的真相.md"里取文件名。
func stimulusFileName(s Stimulus) string {
	ctx := strings.TrimSpace(s.Context)
	if i := strings.LastIndex(ctx, "："); i >= 0 {
		return strings.TrimSpace(ctx[i+len("："):])
	}
	return ctx
}

// SearchBilibili 先用 B 站原生搜索（WBI 签名，不依赖网页搜索开关），
// 失败再退回网页搜索召回 BV 号。
func (w *Watcher) SearchBilibili(ctx context.Context, query string) (*VideoInfo, error) {
	seen := map[string]bool{}
	tryViews := func(bvs []string) *VideoInfo {
		for _, bv := range bvs {
			if seen[bv] {
				continue
			}
			seen[bv] = true
			info, err := w.client.View(ctx, bv)
			if err != nil {
				continue
			}
			if info.Duration < 60 || info.Duration > 1800 || !safeCategory(info.TName) {
				continue
			}
			return info
		}
		return nil
	}

	if bvs, err := w.client.SearchBVIDs(ctx, query); err == nil {
		if info := tryViews(bvs); info != nil {
			return info, nil
		}
	} else {
		logger.Sugar.Debugw("[心灵] B 站原生搜索失败，回退网页搜索", "query", query, "error", err)
	}

	w.stateMu.Lock()
	searcher := w.webSearcher
	w.stateMu.Unlock()
	if searcher == nil {
		return nil, fmt.Errorf("B 站搜索没结果，网页搜索也未启用")
	}
	res, err := searcher(ctx, query+" B站 视频")
	if err != nil {
		return nil, err
	}
	if info := tryViews(bvIDRe.FindAllString(res, -1)); info != nil {
		return info, nil
	}
	return nil, fmt.Errorf("搜索结果里没有合适的视频")
}

// cleanSearchQuery 只接受短、无控制字符、无换行的查询词，避免把整段聊天当搜索词。
func cleanSearchQuery(s string) string {
	s = cleanText(s, 40)
	s = strings.Trim(s, "。！？，、,.!? \t")
	if len([]rune(s)) < 2 {
		return ""
	}
	return s
}

// pickSearchTopic 选一个她真的感兴趣的话题：
// 优先用户明确让她记的话题，其次自我卡里的口味/在做的事。
// 纯本地挑选，不额外调用模型。
func (w *Watcher) pickSearchTopic() string {
	if list, err := w.store.Stimuli("pending", 10); err == nil {
		for _, s := range list {
			if s.Kind == "topic" {
				if q := cleanSearchQuery(s.Context); q != "" {
					return q
				}
			}
		}
	}
	self, err := w.store.Self()
	if err == nil {
		var pool []string
		for _, item := range append(append([]string{}, self.Tastes...), self.Doing...) {
			if q := cleanSearchQuery(item); q != "" {
				pool = append(pool, q)
			}
		}
		if len(pool) > 0 {
			return pool[rand.Intn(len(pool))]
		}
	}
	return ""
}

// ReadWeb 自己打开一个网页，读正文、写理解与要点，落活动日志。
func (w *Watcher) ReadWeb(ctx context.Context, rawURL string) (*WebResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	w.stateMu.Lock()
	reader := w.webReader
	w.stateMu.Unlock()
	if reader == nil {
		return nil, fmt.Errorf("网页阅读未配置")
	}
	rawURL = strings.TrimSpace(rawURL)
	if !isSafeWebURL(rawURL) {
		return nil, fmt.Errorf("这个链接不适合打开（只支持公开的 http/https 网页）")
	}
	if looksLikeDownloadURL(rawURL) {
		return nil, fmt.Errorf("这是文件下载/网盘链接，不是能读的网页")
	}

	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return nil, ErrBusy
	}
	w.busy = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.busy = false
		w.mu.Unlock()
	}()

	start := time.Now()
	text, err := reader(rawURL)
	if err == nil && strings.TrimSpace(text) == "" {
		err = fmt.Errorf("网页没有可读正文")
	}
	if err != nil {
		_ = w.store.FailActivity(err.Error())
		_, _ = w.insertAct(Act{
			Activity: "web", Target: rawURL, OK: false,
			Error: err.Error(), DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	title := webTitleFromText(rawURL, text)
	if err := w.store.BeginActivity("web", title, 0); err != nil {
		return nil, err
	}
	w.addThought("activity_start", fmt.Sprintf("看网页《%s》。", title))

	sum, tokens, sumErr := w.sum.SummarizeWeb(ctx, rawURL, text)
	if sum == nil {
		sum = webFallbackSummary(text)
	}
	if sumErr != nil {
		logger.Sugar.Warnw("[心灵] 网页总结失败，使用回退文案", "url", rawURL, "error", sumErr)
	}

	_ = w.store.FinishActivity("web", title, sum.Summary, sum.Feeling)
	w.applyWatchSatisfaction()

	note := strings.TrimSpace(sum.Feeling)
	if note == "" {
		note = cleanText(sum.Summary, 40)
	}
	w.addThought("activity_done", fmt.Sprintf("《%s》读完了，%s", title, note))

	duration := time.Since(start).Milliseconds()
	result := &WebResult{
		Title:      title,
		URL:        rawURL,
		Summary:    sum.Summary,
		Feeling:    sum.Feeling,
		Tags:       sum.Tags,
		KeyPoints:  sum.KeyPoints,
		Tokens:     tokens,
		DurationMS: duration,
		FinishedAt: nowUnix(),
	}
	payload, _ := json.Marshal(result)
	actID, _ := w.insertAct(Act{
		Activity:   "web",
		Target:     rawURL,
		Title:      title,
		Result:     string(payload),
		Note:       sum.Feeling,
		OK:         sumErr == nil,
		Tokens:     tokens,
		DurationMS: duration,
		Error:      errString(sumErr),
	})
	if sumErr == nil {
		go storeActivityEpisode("web", title, sum.Summary, sum.Feeling, time.Now(), activityRef(actID))
	}
	return result, nil
}
