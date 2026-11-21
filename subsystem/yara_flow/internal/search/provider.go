package websearch

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

// ── 引擎实现 ──
// 每个引擎只负责：构造请求 → 解析自己的 HTML（x/net/html DOM 遍历，避免脆弱正则）→ 返回归一化 ProviderItem。

// searchEngine 单个免费引擎
type searchEngine struct {
	name    string
	baseURL string
	// queryParam 查询词参数名：多数引擎用 q=，搜狗用 query=。
	// 曾写死 q= 导致搜狗永远收不到正确的词 → 返回无结果 → 被健康降级误判为反爬禁用。
	queryParam string
	params     url.Values // 附加查询参数（语言/市场等）
	parse      func(body []byte) ([]ProviderItem, error)
	// resolve 把解析出的跳转链接还原成真实 URL（如搜狗 /link?url=），可为 nil
	resolve func(raw string) string
	client  *http.Client
	// browserHeaders 是否需要补全浏览器特征请求头（仅 Bing 等对裸请求有反爬/302 吸附的引擎开启）
	browserHeaders bool
	// browserFirst 优先用真实浏览器打开搜索页再解析
	browserFirst bool
	// warm 搜索前/命中反爬后的一次性预热回调（如搜狗换新 cookie），可为 nil
	warm func()
}

// ProviderQuery 一次搜索请求
type ProviderQuery struct {
	Text      string
	ResultNum int
}

// Name 引擎名
func (e *searchEngine) Name() string { return e.name }

// errAntiSpider 反爬验证页哨兵错误：命中后换 cookie 重试一次。
var errAntiSpider = errors.New("antispider")

// Search 执行单引擎搜索；搜狗命中反爬页时自动刷一套新 cookie 并重试一次。
func (e *searchEngine) Search(_ context.Context, q ProviderQuery) ([]ProviderItem, error) {
	for attempt := 0; attempt <= 1; attempt++ {
		if attempt > 0 && e.warm != nil {
			// 上一次命中反爬验证页，先从搜狗同族域换一套新 cookie 再重试
			e.warm()
		}
		items, err := e.searchOnce(q)
		if err == nil {
			return items, nil
		}
		if !errors.Is(err, errAntiSpider) || attempt == 1 {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%s 触发反爬(安全验证)页，本次跳过", e.name)
}

// searchURL 构造引擎搜索地址。
func (e *searchEngine) searchURL(text string) string {
	v := url.Values{}
	param := e.queryParam
	if param == "" {
		param = "q"
	}
	v.Set(param, text)
	for k, vals := range e.params {
		for _, val := range vals {
			v.Add(k, val)
		}
	}
	return e.baseURL + "?" + v.Encode()
}

// searchOnce 构造一次请求并解析。
func (e *searchEngine) searchOnce(q ProviderQuery) ([]ProviderItem, error) {
	req, err := http.NewRequest("GET", e.searchURL(q.Text), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultConfig.HTTP.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if e.browserHeaders {
		// Bing 需要补全浏览器头才不被 302 吸附，见 applyBrowserHeaders 说明
		applyBrowserHeaders(req)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s 返回 %d", e.name, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	// 反爬页识别：搜狗限流/风控时返回极小的"安全验证"页而非结果页。
	// 搜狗引擎单独走换 cookie 重试；其它引擎直接按反爬失败处理（健康降级退避）。
	if isAntiSpiderPage(body) {
		return nil, errAntiSpider
	}
	return e.parse(body)
}

// sogouWarmCookie 从搜狗同族视频域预取一套新 Cookie（SNUID/SUV 等）种进共享 CookieJar，
// 后续 web 请求带上新 Cookie，模拟真实访客，降低触发反爬验证页的概率。
// 搜狗按 Cookie 识别风控，只换 IP 往往不够，先刷 Cookie 代价最小。
func sogouWarmCookie(client *http.Client) {
	req, err := http.NewRequest("GET", "https://v.sogou.com/v?ie=utf8&query=&p=40030600", nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", defaultConfig.HTTP.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	resp.Body.Close()
}

// applyBrowserHeaders 给请求补全现代浏览器特征请求头。
// 实测：Bing 对"只有 UA/Accept 的裸请求"直接 302 甩到吸附/验证页；补上
// sec-ch-ua / Sec-Fetch-* / Upgrade-Insecure-Requests 等后返回 200 且与浏览器
// 结果完全一致（不需要伪造 TLS 指纹）。仅对需要它的引擎调用。
func applyBrowserHeaders(req *http.Request) {
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Sec-Ch-Ua", `"Not_A Brand";v="8", "Chromium";v="124", "Microsoft Edge";v="124"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
}

// warmCookie 访问站点首页，把 Set-Cookie 种进共享 CookieJar。
func warmCookie(client *http.Client, pageURL string) {
	req, err := http.NewRequest("GET", pageURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", defaultConfig.HTTP.UserAgent)
	applyBrowserHeaders(req)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	resp.Body.Close()
}

// bingWarmCookie 先打一次 Bing 首页，让共享 CookieJar 记下 MUID 等基础 cookie，
// 模拟真实访客首次访问，避免搜索请求直接被甩到吸附/重定向页而拿不到结果。
func bingWarmCookie(client *http.Client) {
	warmCookie(client, "https://www.bing.com/")
}

// isAntiSpiderPage 通过"页面很小 + 反爬关键词"双重判定，避免误伤正常大页面。
func isAntiSpiderPage(body []byte) bool {
	if len(body) > 30*1024 {
		return false
	}
	low := strings.ToLower(string(body))
	for _, kw := range []string{"antispider", "安全验证", "验证码", "are you a robot"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// ── x/net/html 遍历辅助 ──

func nodeAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func nodeHasClass(n *html.Node, cls string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == cls {
					return true
				}
			}
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// findNodes 深度优先找所有满足条件的节点
func findNodes(n *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if pred(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

// firstNode 找第一个满足条件的节点（先序）
func firstNode(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if pred(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := firstNode(c, pred); f != nil {
			return f
		}
	}
	return nil
}

// ── 引擎解析器 ──

// bingParse 解析 Bing 结果（li.b_algo → h2 a 标题/链接 + p 摘要），解开 /ck/a 重定向
func bingParse(body []byte) ([]ProviderItem, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []ProviderItem
	lis := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "li" && nodeHasClass(n, "b_algo")
	})
	for _, li := range lis {
		// 标题链接在 h2 内，锚定 h2 避免误抓站点面包屑
		h2 := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "h2"
		})
		if h2 == nil {
			continue
		}
		a := firstNode(h2, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && nodeAttr(n, "href") != "" && nodeText(n) != ""
		})
		if a == nil {
			continue
		}
		href := decodeBingURL(nodeAttr(a, "href"))
		if href == "" {
			continue
		}
		title := nodeText(a)
		snippet := ""
		if p := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "p" && nodeText(n) != ""
		}); p != nil {
			snippet = nodeText(p)
		}
		items = append(items, ProviderItem{
			Title:   title,
			URL:     href,
			Snippet: snippet,
			Source:  extractSourceDomain(href),
		})
	}
	return items, nil
}

// mojeekParse 解析 Mojeek 结果（ul.results-standard li → h2 a + p.s）
func mojeekParse(body []byte) ([]ProviderItem, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []ProviderItem
	lis := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "li" && firstNode(n, func(m *html.Node) bool {
			return m.Type == html.ElementNode && m.Data == "h2"
		}) != nil
	})
	for _, li := range lis {
		a := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && nodeAttr(n, "href") != "" && nodeText(n) != ""
		})
		if a == nil {
			continue
		}
		href := nodeAttr(a, "href")
		if !strings.HasPrefix(href, "http") {
			continue
		}
		snippet := ""
		if p := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "p" && nodeText(n) != ""
		}); p != nil {
			snippet = nodeText(p)
		}
		items = append(items, ProviderItem{
			Title:   nodeText(a),
			URL:     href,
			Snippet: snippet,
			Source:  extractSourceDomain(href),
		})
	}
	return items, nil
}

// ddgParse 解析 DuckDuckGo HTML 端点（div.result → a.result__a + a.result__snippet），解开 uddg=
func ddgParse(body []byte) ([]ProviderItem, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []ProviderItem
	divs := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "div" && nodeHasClass(n, "result")
	})
	for _, div := range divs {
		a := firstNode(div, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && nodeHasClass(n, "result__a") && nodeAttr(n, "href") != ""
		})
		if a == nil {
			continue
		}
		href := decodeDDGLink(nodeAttr(a, "href"))
		if !strings.HasPrefix(href, "http") {
			continue
		}
		snippet := ""
		if sp := firstNode(div, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && nodeHasClass(n, "result__snippet")
		}); sp != nil {
			snippet = nodeText(sp)
		}
		items = append(items, ProviderItem{
			Title:   nodeText(a),
			URL:     href,
			Snippet: snippet,
			Source:  extractSourceDomain(href),
		})
	}
	return items, nil
}

// so360Parse 解析 360 搜索（li.res-list → a.title[data-mdurl] 直链 + p.res-desc 摘要）。
// 360 结果项自带 data-mdurl 真实直链，无需跳转还原。
func so360Parse(body []byte) ([]ProviderItem, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []ProviderItem
	lis := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "li" && nodeHasClass(n, "res-list")
	})
	for _, li := range lis {
		a := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" &&
				strings.HasPrefix(nodeAttr(n, "data-mdurl"), "http") && nodeText(n) != ""
		})
		if a == nil {
			continue
		}
		href := nodeAttr(a, "data-mdurl")
		if isSo360Internal(href) {
			continue
		}
		title := nodeText(a)
		snippet := ""
		if p := firstNode(li, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "p" &&
				strings.Contains(nodeAttr(n, "class"), "res-desc") && nodeText(n) != ""
		}); p != nil {
			snippet = nodeText(p)
		}
		items = append(items, ProviderItem{
			Title:   title,
			URL:     href,
			Snippet: snippet,
			Source:  extractSourceDomain(href),
		})
	}
	return items, nil
}

// isSo360Internal 过滤 360 结果里的站内导航/引导链接
func isSo360Internal(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return true
	}
	h := strings.ToLower(u.Hostname())
	return strings.Contains(h, "360.com") || strings.Contains(h, "so.com")
}

// sogouParse 解析搜狗结果（div.vrwrap → h3.vr-title a 标题 + div.fz-mid 摘要）。
// 标题链接为 /link?url= 跳转，真实 URL 由 sogouResolve 后续还原。
func sogouParse(body []byte) ([]ProviderItem, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []ProviderItem
	wraps := findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "div" && nodeHasClass(n, "vrwrap")
	})
	for _, wrap := range wraps {
		a := firstNode(wrap, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && nodeAttr(n, "href") != "" && nodeText(n) != ""
		})
		if a == nil {
			continue
		}
		href := nodeAttr(a, "href")
		if !strings.HasPrefix(href, "/link?url=") && !strings.HasPrefix(href, "http") {
			continue
		}
		snippet := ""
		if d := firstNode(wrap, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "div" &&
				strings.Contains(nodeAttr(n, "class"), "fz-mid") && nodeText(n) != ""
		}); d != nil {
			snippet = nodeText(d)
		}
		items = append(items, ProviderItem{
			Title:   nodeText(a),
			URL:     href,
			Snippet: snippet,
		})
	}
	return items, nil
}

// sogouResolve 还原搜狗 /link?url= 跳转为真实 URL：发送不跟随重定向的请求，读取 Location。
func sogouResolve(client *http.Client) func(string) string {
	return func(raw string) string {
		if strings.HasPrefix(raw, "http") || !strings.HasPrefix(raw, "/link?") {
			return raw
		}
		req, err := http.NewRequest("GET", "https://www.sogou.com"+raw, nil)
		if err != nil {
			return raw
		}
		req.Header.Set("User-Agent", defaultConfig.HTTP.UserAgent)
		req.Header.Set("Referer", "https://www.sogou.com/web")
		noFollow := *client
		noFollow.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		resp, err := noFollow.Do(req)
		if err != nil {
			return raw
		}
		defer resp.Body.Close()
		if loc := resp.Header.Get("Location"); loc != "" {
			if strings.HasPrefix(loc, "http") {
				return loc
			}
			base, _ := url.Parse("https://www.sogou.com")
			if ref, rerr := base.Parse(loc); rerr == nil {
				return ref.String()
			}
			return raw
		}
		// 搜狗多数情况不回 302 Location，而是 200 + JS/meta 跳转（window.location.replace /
		// <meta refresh>），真实地址藏在返回体里，从 body 提取。
		bodyBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		if rerr != nil {
			return raw
		}
		if real := extractRedirectTarget(string(bodyBytes)); strings.HasPrefix(real, "http") {
			return real
		}
		return raw
	}
}

// extractRedirectTarget 从搜狗跳转页返回体提取真实地址（JS location 跳转 / meta refresh）。
func extractRedirectTarget(body string) string {
	if body == "" {
		return ""
	}
	if m := jsRedirectRe.FindStringSubmatch(body); len(m) > 1 && m[1] != "" {
		return strings.TrimSpace(m[1])
	}
	if m := metaRefreshRe.FindStringSubmatch(body); len(m) > 1 {
		for _, g := range m[1:] {
			if g != "" {
				return strings.TrimSpace(g)
			}
		}
	}
	return ""
}

var (
	// window.location.replace("url") / assign('url') / href = "url"
	jsRedirectRe = regexp.MustCompile(`(?is)window\.location\.(?:replace|assign|href)\s*[=(]\s*["']([^"']+)["']`)
	// <meta http-equiv=refresh content="0; URL='url'">（引号可有可无）
	metaRefreshRe = regexp.MustCompile(`(?is)content\s*=\s*["']?[0-9.]+;\s*URL\s*=\s*(?:'([^']+)'|"([^"]+)"|([^'"\s>]+))`)
)

// resolveItems 并发把跳转链接还原为真实 URL（搜狗 /link 需要逐个请求）
func resolveItems(items []ProviderItem, resolve func(string) string) []ProviderItem {
	if resolve == nil {
		return items
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range items {
		if !strings.HasPrefix(items[i].URL, "/link?") {
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if real := resolve(items[idx].URL); strings.HasPrefix(real, "http") {
				items[idx].URL = real
				items[idx].Source = extractSourceDomain(real)
			}
		}(i)
	}
	wg.Wait()
	return items
}

// decodeBingURL 解开 Bing /ck/a 重定向：真实 URL 在 u 参数（base64("a1"+url)）
func decodeBingURL(raw string) string {
	// 直接真实链接
	if strings.HasPrefix(raw, "http") && !strings.Contains(raw, "bing.com/ck/") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if ud := u.Query().Get("u"); ud != "" {
		// "a1" 是 base64 前缀，需在解码前去掉（解码后是二进制，trim 不到）
		encoded := strings.TrimPrefix(ud, "a1")
		for _, enc := range []*base64.Encoding{
			base64.RawURLEncoding, base64.URLEncoding,
			base64.RawStdEncoding, base64.StdEncoding,
		} {
			if dec, derr := enc.DecodeString(encoded); derr == nil && strings.HasPrefix(string(dec), "http") {
				return string(dec)
			}
		}
		if dec, derr := url.QueryUnescape(encoded); derr == nil && strings.HasPrefix(dec, "http") {
			return dec
		}
	}
	if uq := u.Query().Get("q"); strings.HasPrefix(uq, "http") {
		return uq
	}
	return ""
}

// decodeDDGLink 解开 DuckDuckGo 的 uddg= 重定向参数
func decodeDDGLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if uddg := u.Query().Get("uddg"); uddg != "" {
		if dec, derr := url.QueryUnescape(uddg); derr == nil {
			return dec
		}
	}
	return raw
}

// ── RRF 融合 ──

// rrfK RRF 平滑常数
const rrfK = 60.0

// engineOut 单引擎输出（供 RRF 融合）
type engineOut struct {
	name string
	item []ProviderItem
}

// fuseRRF 用 Reciprocal Rank Fusion 融合多引擎结果。
// 忽略各引擎原始分数（不可比），只按名次加权：RRF = Σ 1/(k+rank)。
// 同一 URL 在多个引擎靠前 → 分数高 → 排前面。附 URL 去重 + 每域名上限。
func fuseRRF(engines []engineOut) []ProviderItem {
	score := make(map[string]float64)
	itemByURL := make(map[string]*ProviderItem)

	for _, eg := range engines {
		for i, it := range eg.item {
			u := normalizeURL(it.URL)
			if u == "" {
				continue
			}
			score[u] += 1.0 / (rrfK + float64(i+1))
			if existing, ok := itemByURL[u]; ok {
				if len(it.Snippet) > len(existing.Snippet) {
					clone := it
					itemByURL[u] = &clone
				}
			} else {
				clone := it
				itemByURL[u] = &clone
			}
		}
	}

	type scored struct {
		item *ProviderItem
		sc   float64
	}
	all := make([]scored, 0, len(itemByURL))
	for u, it := range itemByURL {
		dom := firstNonEmpty(it.Source, extractSourceDomain(u))
		sc := score[u] + domainAuthority(dom)
		all = append(all, scored{item: it, sc: sc})
		it.Source = dom
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].sc != all[j].sc {
			return all[i].sc > all[j].sc
		}
		return normalizeURL(all[i].item.URL) < normalizeURL(all[j].item.URL)
	})

	// 每域名最多 2 条，防垃圾站刷屏
	domainCount := make(map[string]int)
	var out []ProviderItem
	for _, s := range all {
		dom := s.item.Source
		if domainCount[dom] >= 2 {
			continue
		}
		domainCount[dom]++
		s.item.Score = s.sc
		out = append(out, *s.item)
	}
	return out
}

// ── 工具函数 ──

// extractSourceDomain 从 URL 提取来源域名
func extractSourceDomain(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// normalizeURL URL 归一化用于去重
func normalizeURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	u.Fragment = ""
	u.RawQuery = ""
	return strings.ToLower(strings.TrimSuffix(u.String(), "/"))
}

// firstNonEmpty 返回第一个非空字符串
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ── 引擎注册表 ──

// engineHealth 单引擎健康记录（连续失败后冷却降级，避免反复拖慢搜索）
type engineHealth struct {
	consecFails int
	skipUntil   time.Time
}

// engineRegistry 并发运行多个引擎并融合
type engineRegistry struct {
	engines []*searchEngine
	log     func(string, ...any)
	mu      sync.Mutex
	health  map[string]*engineHealth
	render  func(url string) (string, error) // 浏览器渲染搜索页，可为 nil
}

// newEngineRegistry 按配置启用引擎
func newEngineRegistry(cfg Config, log func(string, ...any)) *engineRegistry {
	client := &http.Client{Timeout: cfg.HTTP.Timeout}
	// 共享 CookieJar：让搜狗等引擎保存首次响应种下的 SUID/SNUID 等 cookie，
	// 后续请求带上，模拟"同一个真实访客"，降低触发风控的概率。
	jar, _ := cookiejar.New(nil)
	client.Jar = jar
	enabled := make(map[string]bool)
	for _, e := range cfg.Engines {
		if e.Enable {
			enabled[e.Name] = true
		}
	}
	if len(enabled) == 0 {
		for _, e := range DefaultEngineConfigs() {
			enabled[e.Name] = true
		}
	}

	all := []*searchEngine{
		// 主力：www.bing.com 不带市场/地区参数，避免被强制吸附到所在市场（中国市场广告垃圾）。
		// 注意：微软 2025 年退役公开 Bing Search API，HTML 端点受反爬与限流，故保留多端点兜底。
		{name: "bingintl", baseURL: "https://www.bing.com/search", params: url.Values{}, parse: bingParse},
		// 备用：cn.bing.com 同样去掉市场参数
		{name: "bingcn", baseURL: "https://cn.bing.com/search", params: url.Values{}, parse: bingParse},
		// 国内直连多源召回：360(so.com) 直链 + 搜狗(需解 /link?url= 跳转)。
		// 单一引擎会给中国市场广告/歧义垃圾，多源 RRF 交叉共识 + 语义门过滤才稳。
		{name: "so360", baseURL: "https://www.so.com/s", params: url.Values{}, parse: so360Parse},
		// 搜狗必须用 query= 参数名（多数引擎是 q=）。曾写死 q= 导致搜狗永远空结果→被误判反爬禁用。
		// 正确传参 + CookieJar + 反爬页识别后，实测裸请求稳定拿回结果。
		// 命中反爬验证页时在搜狗后端内自动刷一套新 cookie 重试一次（见 Search/sogouWarmCookie）。
		{name: "sogou", baseURL: "https://www.sogou.com/web", queryParam: "query",
			params: url.Values{}, parse: sogouParse,
			warm: func() { sogouWarmCookie(client) }},
		// 国内网络实测不可达/反爬：ddg(html.duckduckgo) 持续超时、mojeek 稳定 403。
		// 保留在启用池会令每次搜索白等超时秒数，故不再默认启用。
	}
	for _, e := range all {
		e.client = client
		if e.name == "sogou" {
			e.resolve = sogouResolve(client)
		}
		// 360 作为中文主力：开启浏览器搜索时优先用真实浏览器打开结果页。
		if e.name == "so360" {
			e.browserFirst = cfg.BrowserSearch
		}
		// 仅 Bing 引擎补全浏览器头并提前预热首页 Cookie，避免首搜被 302 吸附到验证页。
		if strings.HasPrefix(e.name, "bing") {
			e.browserHeaders = true
			if e.warm == nil {
				e.warm = func() { bingWarmCookie(client) }
			}
		}
	}
	// 首次搜索前先种好 Bing 基础 Cookie（同共享 JAR，覆盖 bingintl/bingcn），同步等待避免首搜被 302。
	bingWarmCookie(client)
	// 360 同样先访问首页种 cookie，降低首搜被判为陌生访客的概率。
	warmCookie(client, "https://www.so.com/")

	var list []*searchEngine
	for _, e := range all {
		if enabled[e.name] {
			list = append(list, e)
		}
	}
	return &engineRegistry{engines: list, log: log, health: make(map[string]*engineHealth)}
}

// shouldSkip 判断引擎是否处于冷却期
func (r *engineRegistry) shouldSkip(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[name]
	return h != nil && time.Now().Before(h.skipUntil)
}

// record 记录引擎本次是否"产出有效结果"；连续失败后进入冷却
func (r *engineRegistry) record(name string, useful bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[name]
	if h == nil {
		h = &engineHealth{}
		r.health[name] = h
	}
	if useful {
		h.consecFails = 0
		h.skipUntil = time.Time{}
		return
	}
	h.consecFails++
	if h.consecFails >= 2 {
		h.skipUntil = time.Now().Add(5 * time.Minute)
		if r.log != nil {
			r.log("[搜索] %s 连续失败，降级冷却 5 分钟", name)
		}
	}
}

// search 并发搜索所有启用引擎，RRF 融合后返回 top n；allowBrowserFirst 控制主力引擎是否用浏览器打开搜索页。
func (r *engineRegistry) search(ctx context.Context, query string, n int, allowBrowserFirst bool) ([]ProviderItem, error) {
	if len(r.engines) == 0 {
		return nil, fmt.Errorf("没有可用的搜索后端")
	}

	res := make([]engineOut, len(r.engines))
	var wg sync.WaitGroup
	used := make([]bool, len(r.engines))

	// 浏览器兜底每次搜索最多用一次，避免多个引擎各自拉起浏览器。
	var fbMu sync.Mutex
	fbUsed := false
	tryBrowser := func() bool {
		fbMu.Lock()
		defer fbMu.Unlock()
		if fbUsed {
			return false
		}
		fbUsed = true
		return true
	}

	for i, e := range r.engines {
		if r.shouldSkip(e.name) {
			continue
		}
		used[i] = true
		wg.Add(1)
		go func(idx int, eng *searchEngine) {
			defer wg.Done()
			eCtx, cancel := context.WithTimeout(ctx, defaultFetchSecs*time.Second)
			defer cancel()
			var items []ProviderItem
			var err error
			// 主力引擎优先用真实浏览器打开搜索页，拿到的是真人页面。
			if allowBrowserFirst && eng.browserFirst && r.render != nil && tryBrowser() {
				if html, rerr := r.render(eng.searchURL(query)); rerr == nil {
					if parsed, perr := eng.parse([]byte(html)); perr == nil {
						items = parsed
						if r.log != nil {
							r.log("[搜索] %s 浏览器搜索返回 %d 条", eng.name, len(items))
						}
					}
				}
			}
			if len(items) == 0 {
				items, err = eng.Search(eCtx, ProviderQuery{Text: query, ResultNum: n})
			}
			if (err != nil || len(items) == 0) && r.render != nil && tryBrowser() {
				if html, rerr := r.render(eng.searchURL(query)); rerr == nil {
					if parsed, perr := eng.parse([]byte(html)); perr == nil && len(parsed) > 0 {
						if eng.resolve != nil {
							parsed = resolveItems(parsed, eng.resolve)
						}
						items, err = parsed, nil
						if r.log != nil {
							r.log("[搜索] %s HTTP 被拦，浏览器渲染兜底成功 %d 条", eng.name, len(items))
						}
					}
				}
			}
			if err != nil {
				if r.log != nil {
					r.log("[搜索] %s 失败: %v", eng.name, err)
				}
				r.record(eng.name, false)
				return
			}
			// 还原跳转链接为真实 URL（搜狗 /link?url=）
			if eng.resolve != nil {
				items = resolveItems(items, eng.resolve)
			}
			// 空结果也算无效，触发健康降级
			if len(items) == 0 {
				if r.log != nil {
					r.log("[搜索] %s 返回空结果", eng.name)
				}
				r.record(eng.name, false)
				return
			}
			r.record(eng.name, true)
			res[idx] = engineOut{name: eng.name, item: items}
			if r.log != nil {
				r.log("[搜索] %s 返回 %d 条", eng.name, len(items))
			}
		}(i, e)
	}
	wg.Wait()

	var fuse []engineOut
	for i, rr := range res {
		if used[i] && len(rr.item) > 0 {
			fuse = append(fuse, rr)
		}
	}
	if len(fuse) == 0 {
		return nil, fmt.Errorf("所有搜索后端都未返回结果")
	}

	merged := fuseRRF(fuse)
	if n > 0 {
		merged = boostEntityQuery(merged, query)
	}
	if len(merged) > n {
		merged = merged[:n]
	}
	return merged, nil
}

// boostEntityQuery 短实体型查询（如"哥斯拉同位素""星月智能"）的专名加权。
// 向量/引擎召回会对精确实体词天然稀释：泛化结果（只含"哥斯拉"）灌满 top，
// 真正命中完整短语（"同位素"）的却被挤出截断。这里在 RRF 融合后，
// 对"标题或摘要命中完整查询短语"的条目加权置顶，避免精确专名结果被淹没。
func boostEntityQuery(items []ProviderItem, query string) []ProviderItem {
	if len(items) <= 1 || query == "" {
		return items
	}
	// 仅对短实体型查询生效；长自然语言查询（≥3 有效词）不加权，避免打乱语义排序
	tokens := queryTokens(query)
	if len(tokens) == 0 || len(tokens) > 2 {
		return items
	}
	var all = make([]ProviderItem, len(items))
	copy(all, items)
	type boosted struct {
		it    ProviderItem
		boost float64
	}
	scored := make([]boosted, len(all))
	for i, it := range all {
		text := it.Title + " " + it.Snippet
		b := 0.0
		hit := 0
		for _, tk := range tokens {
			if strings.Contains(text, tk) {
				hit++
			}
		}
		switch {
		case hit >= len(tokens):
			b = 1.0 // 全部查询词命中（含精确短语）：最高优先
		case hit > 0:
			b = 0.5 // 命中部分查询词
		}
		scored[i] = boosted{it: it, boost: b}
	}
	// 命中越全越靠前；同命中度保持原 RRF 序
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].boost > scored[j].boost
	})
	out := make([]ProviderItem, len(scored))
	for i, s := range scored {
		out[i] = s.it
	}
	return out
}

// toSearchResults 归一化条目转 SearchResult
func toSearchResults(items []ProviderItem) []SearchResult {
	out := make([]SearchResult, 0, len(items))
	for _, it := range items {
		out = append(out, SearchResult{
			Title:       it.Title,
			URL:         it.URL,
			Snippet:     it.Snippet,
			Source:      it.Source,
			PublishedAt: it.PublishedAt,
			IsOfficial:  isOfficialDomain(it.Source),
		})
	}
	return out
}

// isOfficialDomain 判断是否为已知官方域（内置白名单）
func isOfficialDomain(domain string) bool {
	d := strings.ToLower(domain)
	d = strings.TrimPrefix(d, "www.")
	official := []string{
		"github.com", "wikipedia.org", "microsoft.com", "apple.com",
		"adobe.com", "jetbrains.com", "nodejs.org", "docker.com",
		"aws.amazon.com", "azure.microsoft.com", "cloud.google.com",
		"zhihu.com", "bilibili.com", "youtube.com", "qidian.com",
		"moegirl.org.cn", "baike.baidu.com",
	}
	return containsString(official, d)
}

// domainAuthority 已知优质来源域名的 RRF 分数小幅加权（多引擎共识之外的正向偏好）。
// 只对内容型权威站生效；返回值为 RRF 项上的固定小加成，避免压过跨引擎共识。
func domainAuthority(domain string) float64 {
	switch strings.ToLower(strings.TrimPrefix(domain, "www.")) {
	case "wikipedia.org", "github.com", "zhihu.com", "bilibili.com",
		"youtube.com", "qidian.com", "moegirl.org.cn", "baike.baidu.com":
		return 0.01
	default:
		return 0
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
