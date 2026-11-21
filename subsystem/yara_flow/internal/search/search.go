package websearch

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ── 检索编排 ──
// 单入口 web_search：
//   清洗 → 原始词直接搜索（不 LLM 改写/不拆子问题）→ 引擎并发搜索 → RRF 融合
//   → 相关门过滤 → 抓取 Top-K 正文 → 正文相关校验 → 结构化返回（不做 LLM 总结）
// 弱证据拒答：相关结果或可抓正文不足以支撑时，返回"未找到相关信息"。

// fetchedPage 抓取到的页面正文
type fetchedPage struct {
	item    ProviderItem
	content string
}

// NewWithLLM 创建检索子系统
func NewWithLLM(cfg Config, provider Provider, debugLog func(format string, args ...any)) *System {
	if cfg.HTTP.UserAgent == "" {
		cfg.HTTP = defaultConfig.HTTP
	}
	if cfg.HTTP.Timeout <= 0 {
		cfg.HTTP.Timeout = time.Duration(defaultFetchSecs) * time.Second
	}
	if cfg.MaxResults <= 0 {
		cfg.MaxResults = defaultMaxResults
	}
	if cfg.MinScore <= 0 {
		cfg.MinScore = defaultMinScore
	}
	if len(cfg.Engines) == 0 {
		cfg.Engines = DefaultEngineConfigs()
	}
	if cfg.Provider == "" && cfg.APIKey != "" {
		cfg.Provider = "deepseek"
	}
	if base := apiBaseFor(cfg.Provider); base != "" && cfg.APIBase == "" {
		cfg.APIBase = base
	}
	s := &System{
		cfg:         cfg,
		llmProvider: provider,
		DebugLog:    debugLog,
		client:      &http.Client{Timeout: cfg.HTTP.Timeout},
	}
	s.engine = newEngineRegistry(cfg, debugLog)
	s.engine.render = s.renderSERPHtml
	return s
}

// SetDebugLogFunc 设置诊断日志回调
func (s *System) SetDebugLogFunc(fn func(format string, args ...any)) {
	s.DebugLog = fn
	if s.engine != nil {
		s.engine.log = fn
	}
	if fn != nil {
		fn("[网页搜索] 诊断日志回调已注入")
	}
}

// SetRerankProvider 注入嵌入模型（语义相关门）
func (s *System) SetRerankProvider(embedding EmbeddingProvider) {
	s.embedding = embedding
	s.reranker = NewReranker(embedding, s.DebugLog)
	if s.reranker != nil && s.cfg.MinScore > 0 {
		s.reranker.SetMinScore(s.cfg.MinScore)
	}
	if s.DebugLog != nil {
		s.DebugLog("[网页搜索] 语义相关嵌入模型已接入（min_score=%.2f）", s.cfg.MinScore)
	}
}

// SetVisionProvider 注入视觉模型（链接图片识别用）
func (s *System) SetVisionProvider(vp VisionProvider) {
	s.visionProvider = vp
}

// SetDownloadFunc 设置下载回调
func (s *System) SetDownloadFunc(fn DownloadFunc) {
	s.downloadFunc = fn
}

// SetDownloadGroupID 设置下载目标群组ID
func (s *System) SetDownloadGroupID(groupID string) {
	s.downloadGroupID = groupID
}

// ProcessLinks 检测并替换消息中的链接为摘要
func (s *System) ProcessLinks(query string) (string, []string) {
	urls := extractURLs(query)
	if len(urls) == 0 {
		return query, nil
	}
	replacedQuery, linkMap := s.processAndReplaceLinks(query)
	descriptions := linkMapToDescriptions(linkMap)
	return replacedQuery, descriptions
}

// linkMapToDescriptions 将链接映射转换为描述列表
func linkMapToDescriptions(linkMap map[string]string) []string {
	if len(linkMap) == 0 {
		return nil
	}
	descs := make([]string, 0, len(linkMap))
	for i := 1; i <= len(linkMap); i++ {
		label := fmt.Sprintf("[链接%d]", i)
		if content, ok := linkMap[label]; ok {
			parts := strings.SplitN(content, "：", 2)
			summary := content
			if len(parts) == 2 {
				summary = parts[1]
			}
			descs = append(descs, fmt.Sprintf("链接%d: %s", i, summary))
		}
	}
	return descs
}

// Search 对外唯一入口：统一单轮检索（并发多引擎→RRF→语义门→抓正文→结构化返回）。
// 不做拆子问题的深度研究。
func (s *System) Search(ctx context.Context, query string) (string, error) {
	urls := extractURLs(query)
	if len(urls) > 0 {
		searchText := stripURLs(query, urls)
		searchText = strings.TrimSpace(searchText)
		if searchText == "" {
			return "查询中仅包含链接，链接内容请使用 fetch_url 工具单独获取。", nil
		}
		query = searchText
	}

	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("搜索查询为空")
	}
	rawQuery := query
	query = normalizeSpokenQuery(query)
	if s.engine == nil {
		return "", fmt.Errorf("搜索子系统未初始化")
	}
	if s.useAPI() {
		if out, err := s.searchViaAPI(ctx, query); err == nil {
			return out, nil
		} else {
			s.markAPIFailure()
			s.debug("Search API 失败，退回引擎抓取: %v", err)
		}
	}
	return s.singleSearch(ctx, rawQuery, query)
}

// singleSearch 单轮：多查询召回 → RRF → 覆盖度排序 → 语义门 → 抓正文 → 结构化返回。
func (s *System) singleSearch(ctx context.Context, rawQuery, searchQuery string) (string, error) {
	queries := expandQueries(rawQuery, searchQuery)
	outs := make([]engineOut, 0, len(queries))
	for i, q := range queries {
		items, err := s.engine.search(ctx, q, s.cfg.MaxResults*2, i == 0)
		if err != nil {
			if len(queries) == 1 {
				return "", err
			}
			continue
		}
		outs = append(outs, engineOut{name: fmt.Sprintf("q%d", i), item: items})
	}
	if len(outs) == 0 {
		return "", fmt.Errorf("所有查询都没有返回结果")
	}
	items := fuseRRF(outs)
	if len(items) == 0 {
		return "未找到相关信息。", nil
	}

	// 先按查询词覆盖度排序过滤，再用语义阈值。
	items, met := RankByCoverage(items, searchQuery)
	if s.reranker != nil {
		items = s.reranker.Gate(items, searchQuery)
	}
	if len(items) == 0 {
		return "未找到相关信息。", nil
	}

	// 抓取 Top-K 正文 + 正文相关校验
	fetchList := items
	if len(fetchList) > defaultMaxFetch {
		fetchList = fetchList[:defaultMaxFetch]
	}
	var fetchedAll []fetchedPage
	pages := map[string]fetchedPage{}
	sem := make(chan struct{}, 6)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, it := range fetchList {
		wg.Add(1)
		go func(it ProviderItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			body := s.fetchPageText(it.URL)
			if body == "" {
				return
			}
			if s.reranker != nil && !s.reranker.ContentRelevant(searchQuery, body) {
				return
			}
			mu.Lock()
			pages[it.URL] = fetchedPage{item: it, content: body}
			mu.Unlock()
		}(it)
	}
	wg.Wait()

	// 按相关门里的名次回收正文，不用并发完成顺序。
	for _, it := range items {
		if p, ok := pages[it.URL]; ok {
			fetchedAll = append(fetchedAll, p)
		}
	}

	// 结构化返回：把抓取到的原始正文/结果交给上层 Planner 自行判断与总结，
	// 搜索只召回结构化条目，不做 LLM 总结，也不判断信息是否足够。
	var out string
	if len(fetchedAll) > 0 {
		out = formatFetched(fetchedAll)
	} else {
		out = formatItems(items)
	}
	if !met {
		out = WeakResultNotice + "\n\n" + out
	}
	return out, nil
}

// formatItems 无 LLM 时的结构化返回（纯结果列表）
func formatItems(items []ProviderItem) string {
	if len(items) == 0 {
		return "未找到相关信息。"
	}
	var b strings.Builder
	b.WriteString(ExternalWebNotice + "\n\n")
	shown := 0
	for i, it := range items {
		if i >= 10 {
			break
		}
		shown++
		b.WriteString(fmt.Sprintf("%d. %s\n   %s (%s)\n   %s\n\n", i+1, it.Title, it.URL, it.Source, it.Snippet))
	}
	if len(items) > shown {
		b.WriteString(fmt.Sprintf("（只显示前 %d 条，共 %d 条；换个更具体的词再搜）\n", shown, len(items)))
	}
	return strings.TrimSpace(b.String())
}

// formatFetched 无 LLM 时的结构化返回（带正文片段）
func formatFetched(fetched []fetchedPage) string {
	if len(fetched) == 0 {
		return "未找到相关信息。"
	}
	var b strings.Builder
	b.WriteString(ExternalWebNotice + "\n\n")
	shown := 0
	for i, f := range fetched {
		if i >= 10 {
			break
		}
		shown++
		b.WriteString(fmt.Sprintf("%d. %s\n   %s (%s)\n   %s\n\n",
			i+1, f.item.Title, f.item.URL, f.item.Source, snippetWithEllipsis(f.content, resultSnippetChars)))
	}
	if len(fetched) > shown {
		b.WriteString(fmt.Sprintf("（只显示前 %d 条，共 %d 条；换个更具体的词再搜）\n", shown, len(fetched)))
	}
	return strings.TrimSpace(b.String())
}

// snippetWithEllipsis 截断正文片段，并留下省略号，让模型知道这里被切过。
func snippetWithEllipsis(text string, max int) string {
	if len([]rune(text)) <= max {
		return text
	}
	return truncateText(text, max) + "…"
}

// spokenFillers 口语查询里的填充词：清掉后留下的才是检索词。
var spokenFillers = []string{
	"什么什么的", "什么什么", "什么的", "之类的", "这种", "那种",
	"那个", "这个", "来着", "叫什么", "叫啥",
	"我想找", "帮我找", "帮我搜", "有没有", "推荐一下", "求推荐", "一个", "一款",
}

// vagueMarkers 说明用户只是“记得个大概、想不起来叫什么”，需要用相关词扩搜。
var vagueMarkers = []string{"什么什么", "什么的", "忘了", "叫什么", "叫啥", "来着", "那个", "有没有"}

// expandQueries 对模糊回忆型查询追加两三个相关检索词，其余查询原样返回。
func expandQueries(raw, normalized string) []string {
	out := []string{normalized}
	vague := false
	for _, m := range vagueMarkers {
		if strings.Contains(raw, m) {
			vague = true
			break
		}
	}
	if !vague {
		return out
	}
	for _, suffix := range []string{" 推荐 盘点", " 题材"} {
		if !strings.Contains(normalized, strings.TrimSpace(suffix)) {
			out = append(out, normalized+suffix)
		}
	}
	return out
}

// normalizeSpokenQuery 把“梦什么什么的游戏”这类口语清理成“梦 游戏”。
// 清理后为空时保留原查询。
func normalizeSpokenQuery(q string) string {
	q = strings.TrimSpace(q)
	if q == "" {
		return q
	}
	out := q
	for _, f := range spokenFillers {
		out = strings.ReplaceAll(out, f, " ")
	}
	out = strings.Join(strings.Fields(out), " ")
	out = strings.Trim(out, "，。！？、,.!? ")
	if out == "" {
		return q
	}
	return out
}

// renderSERPHtml 用无头浏览器打开搜索页并返回 HTML。
func (s *System) renderSERPHtml(rawURL string) (string, error) {
	s.EnsureBrowser()
	s.browserMu.Lock()
	br := s.browserRenderer
	s.browserMu.Unlock()
	if br == nil {
		return "", fmt.Errorf("浏览器不可用")
	}
	s.beginBrowserUse()
	defer s.endBrowserUse()
	return br.RenderPage(rawURL)
}

// Close 释放资源（浏览器由 CloseBrowser 单独管理）
func (s *System) Close() {
	s.CloseBrowser()
}

// EnsureBrowser 懒加载浏览器渲染器（供浏览器 Agent 使用）
func (s *System) EnsureBrowser() {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()

	if s.browserRenderer != nil {
		return
	}
	cr := NewChromeRendererWithProfile(60*time.Second, s.cfg.BrowserProfile, s.DebugLog)
	if cr == nil {
		if s.DebugLog != nil {
			s.DebugLog("[浏览器] 初始化失败，浏览器 Agent 将不可用")
		}
		return
	}
	cr.SetDebugLog(s.DebugLog)
	s.browserRenderer = cr
	s.browserUses = 0
}

// CloseBrowser 关闭浏览器渲染器
func (s *System) CloseBrowser() {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()

	if s.browserIdle != nil {
		s.browserIdle.Stop()
		s.browserIdle = nil
	}
	if s.browserRenderer != nil {
		s.browserRenderer.Close()
		s.browserRenderer = nil
	}
	s.browserUses = 0
}

// beginBrowserUse 记录一次渲染开始。
func (s *System) beginBrowserUse() {
	s.browserMu.Lock()
	s.browserActive++
	s.browserMu.Unlock()
}

// endBrowserUse 记录一次渲染结束；达到次数或空闲超时后回收浏览器，控制内存增长。
func (s *System) endBrowserUse() {
	const maxUses = 30
	s.browserMu.Lock()
	s.browserActive--
	if s.browserActive < 0 {
		s.browserActive = 0
	}
	s.browserUses++
	recycle := s.browserUses >= maxUses && s.browserActive == 0
	if s.browserIdle != nil {
		s.browserIdle.Stop()
	}
	s.browserIdle = time.AfterFunc(5*time.Minute, s.CloseBrowser)
	s.browserMu.Unlock()
	if recycle {
		s.CloseBrowser()
	}
}
