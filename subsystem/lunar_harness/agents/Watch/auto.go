package Watch

// auto.go 月华的观影工具：选片 → 看一段 → 把结果交回月华。
//
// 观影是月华的主动工具（`watch`）：琉璃在聊天里喊她去看，她在自己的回合里
// 同步走完挑片与观看，片子、句柄、观看区间与观感全部作为工具结果返回。
// 工具结果由她自己在聊天里说给琉璃听，这条链路不向外发任何消息。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/multimodal"
)

// Result 一次观影的结果：片子信息、句柄、观看区间与观感。
type Result struct {
	// Title 视频标题
	Title string
	// Bvid BV 号
	Bvid string
	// Link 视频页地址
	Link string
	// Handle 视频页句柄（@V.xxx）；登记失败时为空
	Handle string
	// Segment 实际观看的时间区间
	Segment multimodal.MediaSegment
	// Impression 观感正文
	Impression string
}

// Text 把结果排版成模型能直接说出口的工具结果。
//
// 句柄单独列一行：之后任何 fetch_resources 都能直接命中这段观感，不必重新看一遍。
func (r Result) Text() string {
	var builder strings.Builder
	builder.WriteString("我看了《")
	builder.WriteString(r.Title)
	builder.WriteString("》\nBV 号：")
	builder.WriteString(r.Bvid)
	builder.WriteString("\n链接：")
	builder.WriteString(r.WatchedLink())
	builder.WriteString("（点开直接跳到这一段）")
	if r.Handle != "" {
		builder.WriteString("\n句柄：")
		builder.WriteString(r.Handle)
		builder.WriteString("（之后用 fetch_resources 取它即可拿到这段观感）")
	}
	if r.Impression != "" {
		builder.WriteString("\n观感（")
		builder.WriteString(multimodal.FormatSeconds(r.Segment.Start))
		builder.WriteString("–")
		builder.WriteString(multimodal.FormatSeconds(r.Segment.End))
		builder.WriteString("）：\n")
		builder.WriteString(strings.TrimSpace(r.Impression))
	}
	return builder.String()
}

// watchedLink 带观看起点的视频地址：`?t=<秒>` 是 B 站的时间参数，
// 前端把链接拆成卡片后点开就直接落在她看的那一分钟。
func (r Result) WatchedLink() string {
	if r.Link == "" {
		return ""
	}
	if r.Segment.Start < 1 {
		return r.Link
	}
	return fmt.Sprintf("%s?t=%d", r.Link, int(r.Segment.Start))
}

// Run 执行一次观影：挑片、看一段、登记视频页句柄，返回可直接说出口的结果。
//
// 失败只返回错误，由工具体系回填给模型；不 panic、不重试、不向外发消息。
func Run(ctx context.Context, instruction string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, autoWatchTimeout)
	defer cancel()

	// 1. 打开窗口：会话已存活时复用，不重复开窗。
	session := bilibili.Default()
	if err := session.EnsureOpen(); err != nil {
		return Result{}, fmt.Errorf("打开 B 站窗口失败: %w", err)
	}

	// 2. 候选：有具体条件时按条件检索，检索不可用时退回热门。
	candidates, err := watchCandidates(instruction)
	if err != nil {
		return Result{}, err
	}

	// 3. 选片 + 试播：会员 / 付费 / 地区限制的片子拿不到播放地址时，
	//    换下一条候选再选，而不是让整次观影失败。
	tried := make(map[string]bool, autoWatchAttempts)
	var playbackErr error
	for attempt := 0; attempt < autoWatchAttempts; attempt++ {
		pool := withoutVideos(candidates, tried)
		if len(pool) == 0 {
			break
		}
		choice, reason, err := selectVideo(ctx, pool, instruction)
		if err != nil {
			return Result{}, err
		}
		impression, segment, err := WatchSegment(ctx, choice.Bvid)
		if err != nil {
			if errors.Is(err, bilibili.ErrPlayURLUnavailable) && attempt+1 < autoWatchAttempts {
				tried[choice.Bvid] = true
				logger.Warn(Module, "《%s》拿不到播放地址，换下一条候选: %v", choice.Title, err)
				continue
			}
			playbackErr = err
			break
		}
		handle, err := storeVideoSummary(choice.Bvid, choice.Title, impression)
		if err != nil {
			logger.Warn(Module, "登记视频页句柄失败（观感仍随工具结果返回）: %v", err)
		}

		result := Result{
			Title:      choice.Title,
			Bvid:       choice.Bvid,
			Link:       videoLink(choice.Bvid),
			Handle:     handle,
			Segment:    segment,
			Impression: impression,
		}
		logger.Info(Module, "观看《%s》%s–%s（%s）", choice.Title,
			multimodal.FormatSeconds(segment.Start), multimodal.FormatSeconds(segment.End), reason)
		return result, nil
	}
	if playbackErr != nil {
		return Result{}, playbackErr
	}
	return Result{}, fmt.Errorf("候选视频都拿不到播放地址")
}

// watchCandidates 按观影条件准备候选：条件能提炼出检索词时先检索，
// 检索失败或没有结果时退回热门列表。
func watchCandidates(instruction string) ([]bilibili.VideoBrief, error) {
	keyword := watchSearchKeyword(instruction)
	if keyword != "" {
		items, err := bilibili.SearchVideos(keyword, autoWatchCandidates)
		if err == nil && len(items) > 0 {
			logger.Info(Module, "按「%s」检索到 %d 条候选", keyword, len(items))
			return items, nil
		}
		if err != nil {
			logger.Warn(Module, "按「%s」检索失败，退回热门候选: %v", keyword, err)
		}
	}
	return bilibili.Popular(autoWatchCandidates)
}

// watchSearchKeyword 从观影条件里提炼检索词：
// 取第一个分句，去掉「找一段 / 想看 / 帮我」这类指令性前缀。
func watchSearchKeyword(instruction string) string {
	text := strings.TrimSpace(instruction)
	if text == "" {
		return ""
	}
	if i := strings.IndexAny(text, "，,。；;！!？?\n"); i >= 0 {
		text = text[:i]
	}
	// 长前缀排在短前缀前面，避免「找」先把「找一段」吃掉。
	prefixes := []string{
		"帮我", "给我", "麻烦",
		"想看看", "想看", "要看看", "要看",
		"找一段", "找一个", "找一部", "找点", "找",
		"看一段", "看看", "来一段", "来点",
	}
	for _, prefix := range prefixes {
		text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), prefix))
	}
	switch text {
	case "随便", "都行", "随便看看", "随便看看都行":
		return ""
	}
	return text
}

// withoutVideos 返回还没有试过的候选。
func withoutVideos(candidates []bilibili.VideoBrief, skip map[string]bool) []bilibili.VideoBrief {
	out := make([]bilibili.VideoBrief, 0, len(candidates))
	for _, item := range candidates {
		if !skip[item.Bvid] {
			out = append(out, item)
		}
	}
	return out
}

// videoLink 视频固定地址。
func videoLink(bvid string) string {
	return "https://www.bilibili.com/video/" + bvid
}
