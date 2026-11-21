package viewer

// watch_directed.go 对话者点名的观影准备。
//
// 人格对话通过 life_planning 触发看视频时，instruction 就是这次想看的内容。
// 这里用它独立搜索一次 B 站，采集元信息、入队、切片段下载，并让同一个浏览器窗口
// 停在对应视频页；随后由 watch_branch 直接观看这一支，不再从待看列表里另选。
//
// 与批量补齐管线的区别：点名视频不经过内容审核（对话者明确要看这一支），
// 也不占用待看列表补齐的时间预算；任何一步失败都返回错误，由调用方回退到待看列表。

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/viewerstore"
)

// prepareDirectedWatch 按 instruction 搜索、下载一支视频，并返回可观看的片段与会话。
func prepareDirectedWatch(ctx context.Context, instruction string) (directedWatch, error) {
	keyword := directedSearchKeyword(instruction)
	if keyword == "" {
		return directedWatch{}, fmt.Errorf("没有可用于搜索的内容")
	}
	w, err := openBilibiliBrowser()
	if err != nil {
		return directedWatch{}, fmt.Errorf("打开 Bilibili 页面失败: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			w.close()
		}
	}()
	if err := w.ensureLogin(); err != nil {
		return directedWatch{}, fmt.Errorf("B站账号未登录: %w", err)
	}

	deps := defaultWatchlistDeps()
	target := "https://search.bilibili.com/all?keyword=" + url.QueryEscape(keyword)
	if err := w.navigate(target, 25*time.Second); err != nil {
		return directedWatch{}, fmt.Errorf("打开搜索结果页失败: %w", err)
	}
	w.wait(2 * time.Second)
	links, err := w.collectVideoLinks(directedWatchCandidates)
	if err != nil {
		return directedWatch{}, fmt.Errorf("读取搜索结果失败: %w", err)
	}
	link, ok := pickDirectedLink(links, deps)
	if !ok {
		return directedWatch{}, fmt.Errorf("没有找到与「%s」匹配的新视频", keyword)
	}

	item, err := collectWatchItem(w, link, deps)
	if err != nil {
		return directedWatch{}, fmt.Errorf("采集视频信息失败: %w", err)
	}
	// 对话者点名要看这一支：跳过内容审核，直接入队并下载。
	item.approved = true
	item.rejectReason = ""
	if _, err := persistWatchItems([]*watchItem{item}, deps); err != nil {
		return directedWatch{}, fmt.Errorf("加入待看列表失败: %w", err)
	}
	result := WatchlistResult{}
	budget := newWatchlistBudget(deps.budget.total, deps.budget.perItem, deps.now)
	downloadWatchItems(ctx, []*watchItem{item}, deps, &result, budget)
	bv := item.record.Info.Bvid
	seg, found, err := firstDownloadedSegment(bv)
	if err != nil {
		return directedWatch{}, err
	}
	if !found {
		return directedWatch{}, fmt.Errorf("视频《%s》已入队，但片段没有下载成功", item.record.Info.Title)
	}

	// 浏览器停在对应视频页：观看与评论都基于这一页。
	if err := w.navigate(link.Href, 30*time.Second); err != nil {
		logger.Warn("BilibiliViewer", "[看视频] 打开视频页失败（继续）: %v", err)
	}
	w.wait(1500 * time.Millisecond)
	pool, followErr := w.specialFollows()
	if followErr != nil {
		logger.Warn("BilibiliViewer", "[看视频] 读取特别关注失败，评论降级为不 @: %v", followErr)
	}
	logger.Info("BilibiliViewer", "[看视频] 按对话者要求找到《%s》（%s），已下载并准备观看", item.record.Info.Title, bv)
	keep = true
	return directedWatch{
		Segment: seg,
		Session: &browserMentionSession{w: w, candidates: pool, sleep: time.Sleep},
	}, nil
}

// directedSearchKeyword 把 instruction 收成一次搜索词：合并空白并限长。
func directedSearchKeyword(instruction string) string {
	fields := strings.Fields(instruction)
	if len(fields) == 0 {
		return ""
	}
	keyword := strings.Join(fields, " ")
	runes := []rune(keyword)
	if len(runes) > directedSearchRunes {
		keyword = string(runes[:directedSearchRunes])
	}
	return keyword
}

// pickDirectedLink 取第一条没看过、也不在待看列表里的搜索结果。
func pickDirectedLink(links []videoLink, deps watchlistDeps) (videoLink, bool) {
	seen := seenSnapshot()
	for _, link := range links {
		bv := bvidOf(link.Href)
		if bv == "" || seen[bv] {
			continue
		}
		if _, ok, err := deps.loadVideo(bv); err != nil || ok {
			continue
		}
		return link, true
	}
	return videoLink{}, false
}

// firstDownloadedSegment 取一个已下载、未观看的片段。
func firstDownloadedSegment(bv string) (viewerstore.WatchSegment, bool, error) {
	segments, err := viewerstore.LoadSegments(bv)
	if err != nil {
		return viewerstore.WatchSegment{}, false, fmt.Errorf("读取视频片段失败: %w", err)
	}
	for _, segment := range segments {
		if segment.Downloaded && !segment.Watched && strings.TrimSpace(segment.Path) != "" {
			return segment, true, nil
		}
	}
	return viewerstore.WatchSegment{}, false, nil
}
