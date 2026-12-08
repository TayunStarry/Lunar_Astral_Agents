package WebCrawler

// pages.go 两套页面的详情采集：
//   - 「网页搜索:首页」是常驻窗口（见 home.go），本次检索不关闭；
//   - 「网页搜索:详情」按筛选结果同时打开全部窗口，每扇窗口加载完成即开始
//     滚动提取（不等待其他页面），全部结束后统一关闭窗口。
//
// 打开失败或提取不到有效正文的页面直接舍弃，不进入摘要与报告流程。

import (
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/internal/textutil"
	"fmt"
	"strings"
	"sync"
	"time"
)

// detailWindowTitles 详情页窗口标题（含序号，便于在多窗口间辨认）
func detailWindowTitles(n int) []string {
	titles := make([]string, n)
	for i := 0; i < n; i++ {
		titles[i] = fmt.Sprintf("网页搜索:详情 %d/%d", i+1, n)
	}
	return titles
}

// planDetailPages 从搜索结果中筛选出需要同时打开的详情页链接：
// 无效链接与页内重复舍弃，近期已访问的跳过，最多返回 n 条。
func planDetailPages(outcome searchOutcome, cache *PageCache, n int) []SearchHit {
	targets := make([]SearchHit, 0, n)
	visited := map[string]bool{} // 结果列表内去重：同一页面只打开一次

	for _, hit := range outcome.Extract.Results {
		if len(targets) >= n {
			break
		}
		key := normalizeURL(hit.URL)
		if key == "" || visited[key] {
			logger.Info("CrystalAstral", "Web-Search 跳过重复/无效链接: %s", textutil.TruncateRunes(hit.URL, 512))
			continue
		}
		visited[key] = true
		if cache.fresh(key) {
			logger.Info("CrystalAstral", "Web-Search 跳过近期已访问页面: %s", textutil.TruncateRunes(hit.URL, 512))
			continue
		}
		targets = append(targets, hit)
	}
	return targets
}

// collectDetailPages 用「网页搜索:详情」窗口同时打开全部目标页面：
// 每扇窗口各自「打开 → 导航 → 滚动提取」，谁的页面先就绪谁先开始提取，
// 不再等全部窗口加载完再统一提取；全部结束后统一关闭窗口。
// 返回按打开顺序排列的采集结果。
func collectDetailPages(targets []SearchHit, cfg Config, deadline time.Time) ([]PageCapture, bool) {
	if time.Now().After(deadline) {
		return nil, true
	}
	titles := detailWindowTitles(len(targets))
	sessions := make([]*browser.WebViewSession, len(targets))
	captures := make([]PageCapture, len(targets))
	ok := make([]bool, len(targets))
	interrupted := false

	// 单页配额 = 总提取上限 ÷ 计划页面条目数，与首页配额同一口径均分。
	// 各页独立走查，配额在开跑前算好，避免并发期读取配置。
	perPage := cfg.PerPageChars(cfg.DetailCount() + 1)

	// 每页一条流水线：窗口就绪即导航，导航完成即提取，互不等待
	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if time.Now().After(deadline) {
				logger.SubWarn("CrystalAstral", "WebSearch", "总时长已超限，跳过详情页: %s", textutil.TruncateRunes(targets[i].URL, 512))
				return
			}
			sess, err := browser.OpenWebViewSession("", titles[i], 960, 720)
			if err != nil {
				logger.SubWarn("CrystalAstral", "WebSearch", "详情页打开失败，舍弃该网页: %s (%v)", textutil.TruncateRunes(targets[i].URL, 512), err)
				return
			}
			sessions[i] = sess

			if err := navTo(sess, targets[i].URL, 15*time.Second, 1200*time.Millisecond); err != nil {
				logger.SubWarn("CrystalAstral", "WebSearch", "详情页加载失败，舍弃该网页: %s (%v)", textutil.TruncateRunes(targets[i].URL, 512), err)
				return
			}
			// 本页加载完成即提取正文，不等待其他详情页
			walk := walkPage(sess, perPage, cfg, deadline, nil)
			if strings.TrimSpace(walk.Text) == "" {
				logger.SubWarn("CrystalAstral", "WebSearch", "页面未提取到有效正文，舍弃该网页: %s", textutil.TruncateRunes(targets[i].URL, 512))
				return
			}
			captures[i] = PageCapture{
				Title:     textutil.FirstNonEmpty(walk.Title, targets[i].Title),
				URL:       textutil.FirstNonEmpty(walk.URL, targets[i].URL),
				Text:      walk.Text,
				TextChars: walk.TextChars,
			}
			captures[i].Domain = domainOf(captures[i].URL)
			ok[i] = true
		}(i)
	}
	wg.Wait()

	// 用户在截止时间前手动关窗导致未采到正文视为中断（以已采集信息收尾）；
	// 已经提取完的页面不受后续关窗影响。
	for i, sess := range sessions {
		if sess != nil && !ok[i] && !sess.IsAlive() && !time.Now().After(deadline) {
			interrupted = true
		}
	}

	// 统一关闭全部详情窗口（首页窗口不在此列）
	for _, sess := range sessions {
		if sess != nil {
			sess.Close()
		}
	}

	intels := make([]PageCapture, 0, len(targets))
	for i := range captures {
		if ok[i] {
			intels = append(intels, captures[i])
		}
	}
	return intels, interrupted
}

// cacheCaptures 把成功采集的页面写入「近期已访问」缓存。
// 统一摘要尚未产出，此处以正文前段作为记录内容，保证下次能识别为近期已访问。
func cacheCaptures(cache *PageCache, captures []PageCapture) {
	for _, cap := range captures {
		summary := textutil.HardCutRunesWithNotice(cap.Text, 512)
		key := normalizeURL(cap.URL)
		cache.put(key, cap.Title, cap.Domain, summary)
	}
}
