package websearch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// ── 正文 Reader ──
// 纯 HTTP 抓取 + readability 式正文提取；薄内容（疑似 SPA 空壳）时兜底读内嵌 JSON
// （__NEXT_DATA__ / __INITIAL_STATE__ / ld+json 等），不再依赖浏览器渲染。

// fetchHTML 抓取页面原始 HTML（带 UA、重试、超时）
func (s *System) fetchHTML(rawURL string) (string, error) {
	url := normalizeFetchURL(rawURL)
	if url == "" {
		return "", fmt.Errorf("无效URL（既非绝对地址也非可还原跳转）: %q", rawURL)
	}
	client := s.client
	if client == nil {
		client = &http.Client{Timeout: time.Duration(defaultFetchSecs) * time.Second}
	}
	var lastErr error
	retries := defaultConfig.HTTP.MaxRetries
	if retries <= 0 {
		retries = 1
	}
	for i := 0; i < retries; i++ {
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", defaultConfig.HTTP.UserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(defaultConfig.HTTP.RetryBackoff)
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
		resp.Body.Close()
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if resp.StatusCode >= 400 {
			lastErr = &httpError{code: resp.StatusCode}
			continue
		}
		ct := resp.Header.Get("Content-Type")
		if !isReadableContentType(ct) || looksBinary(body) {
			return "", &httpError{code: resp.StatusCode, msg: "非网页内容"}
		}
		return decodeWebBody(body, ct), nil
	}
	return "", lastErr
}

// isReadableContentType 只把网页/文本类响应当成"可以读的正文"，
// 直接拒绝压缩包、图片、音视频、Office 文档等下载链接，避免把二进制塞给总结模型。
func isReadableContentType(ct string) bool {
	low := strings.ToLower(strings.TrimSpace(ct))
	if low == "" {
		return true // 有些站点不返回 Content-Type，交给 looksBinary 兜底
	}
	if strings.HasPrefix(low, "text/") {
		return true
	}
	return strings.Contains(low, "html") || strings.Contains(low, "xml") || strings.Contains(low, "json")
}

// looksBinary 粗略判断响应体是不是二进制：含 NUL 或控制字符比例过高即视为文件下载。
func looksBinary(body []byte) bool {
	n := len(body)
	if n > 4096 {
		n = 4096
	}
	if n == 0 {
		return false
	}
	bad := 0
	for _, b := range body[:n] {
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			bad++
		}
	}
	return bad*20 > n
}

var metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]+charset\s*=\s*["']?\s*([a-z0-9_\-]+)`)

// decodeWebBody 把响应体按声明的字符集转成 UTF-8；GBK 系页面（大量老站点）不再乱码。
func decodeWebBody(body []byte, ct string) string {
	cs := charsetOf(ct, body)
	if cs != "" && !strings.HasPrefix(cs, "utf-8") && cs != "utf8" {
		if out, ok := decodeWithCharset(cs, body); ok {
			return out
		}
	}
	if utf8.Valid(body) {
		return string(body)
	}
	// 没声明字符集但也不是合法 UTF-8：按中文站点最常见的 GB18030 再试一次。
	if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), body); err == nil {
		return string(out)
	}
	return string(body)
}

func charsetOf(ct string, body []byte) string {
	if _, params, err := mime.ParseMediaType(ct); err == nil {
		if cs := strings.ToLower(strings.TrimSpace(params["charset"])); cs != "" {
			return cs
		}
	}
	head := body
	if len(head) > 4096 {
		head = head[:4096]
	}
	if m := metaCharsetRe.FindSubmatch(head); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(string(m[1])))
	}
	return ""
}

func decodeWithCharset(cs string, body []byte) (string, bool) {
	switch cs {
	case "gbk", "gb2312", "gb18030", "x-gbk":
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), body)
		return string(out), err == nil
	default:
		return "", false
	}
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return http.StatusText(e.code)
}

// normalizeFetchURL 兜底归一化抓取 URL：
//  1. 已是 http(s) 绝对地址 → 原样返回；
//  2. 形如 /link?url=xxx 的搜索引擎跳转相对链接 → 尽量从 url 参数里解出真实地址；
//  3. 其余相对路径 / 无协议 → 返回空串，由调用方跳过，避免 "unsupported protocol scheme" 空转。
func normalizeFetchURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return s
	}
	// 跳转链接：/link?url=真实地址 或 /link?url=编码地址
	if strings.HasPrefix(s, "/link") {
		q := s
		if i := strings.IndexByte(q, '?'); i >= 0 {
			q = q[i+1:]
		}
		if qv, err := url.ParseQuery(q); err == nil {
			for _, k := range []string{"url", "target", "u", "go"} {
				if v := qv.Get(k); strings.HasPrefix(v, "http") {
					return v
				}
			}
		}
	}
	return ""
}

// isAbsoluteURL 判断是否为可直接抓取/导航的 http(s) 绝对地址。
func isAbsoluteURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https")
}

// fetchPageText 抓取并提取正文（供链接处理 / 搜索正文抓取共用），返回截断后的纯文本。
// 两级兜底：
//  1. HTTP 快路径：直接抓 HTML → readability 提取；SPA 空壳再尝试内嵌 JSON（__NEXT_DATA__ 等）。
//  2. 浏览器渲染兜底：HTTP 失败 / 被 WAF 反爬拦截（雷池/SafeLine 挑战页等）/ 提取为空壳时，
//     懒加载 ChromeRenderer 用无头浏览器渲染（自带反检测脚本 + XHR 接口数据拦截），再提取正文。
func (s *System) fetchPageText(rawURL string) string {
	s.debug("fetchPageText 开始 URL=%s", rawURL)
	htmlStr, err := s.fetchHTML(rawURL)
	if err != nil || htmlStr == "" {
		// HTTP 层失败（反爬 4xx / WAF 拦截页 / 无效相对链接等），尝试浏览器渲染。
		// 注意：搜狗 /link?url= 加密跳转在引擎层还原失败时会以相对链接漏到此处，
		// 浏览器无法导航相对路径（会报 -32000 无效导航），直接跳过，避免白耗一次渲染。
		if !isAbsoluteURL(rawURL) {
			s.debug("fetchPageText 相对跳转链接未还原，跳过浏览器渲染 URL=%s", rawURL)
			return ""
		}
		s.debug("fetchPageText HTTP失败或空 err=%v，转浏览器渲染", err)
		return s.fetchPageTextViaBrowser(rawURL, "")
	}
	if text, title := extractPageContent(htmlStr); text != "" {
		if isErrorBody(text) {
			s.debug("fetchPageText 命中错误响应体，视为抓取失败 text_len=%d", len([]rune(text)))
			return ""
		}
		s.debug("fetchPageText HTTP快路径命中 text_len=%d", len([]rune(text)))
		return composePageText(text, title)
	}
	// 正文提取为空壳（SPA / WAF 挑战页），尝试浏览器渲染
	s.debug("fetchPageText 正文为空壳 html_len=%d，转浏览器渲染", len(htmlStr))
	return s.fetchPageTextViaBrowser(rawURL, htmlStr)
}

// PageText 只抓取网页正文，不做链接分类、不下载、不识别图片。
// 供心灵模块自动阅读使用，避免"读个网页"触发下载等副作用。
func (s *System) PageText(rawURL string) string {
	if !isAbsoluteURL(rawURL) {
		return ""
	}
	return s.fetchPageText(rawURL)
}

// debug 打点日志（DebugLog 为空时静默）
func (s *System) debug(format string, args ...any) {
	if s.DebugLog != nil {
		s.DebugLog(format, args...)
	}
}

// fetchPageTextViaBrowser 用无头浏览器渲染页面并提取正文。
// fallbackHTML 为非空时先做 WAF 特征识别（命中即直接渲染，省一次浏览器导航）。
func (s *System) fetchPageTextViaBrowser(rawURL, fallbackHTML string) string {
	// 低效域名记忆：该域名此前渲染后正文极短（反爬/登录墙壳），短期内不再开浏览器白耗
	if s.isFailDomain(rawURL) {
		s.debug("fetchPageText 低效域名命中，跳过浏览器渲染 URL=%s", rawURL)
		return ""
	}
	if fallbackHTML != "" && !isWAFChallengePage(fallbackHTML) {
		// 已有 HTML 但正文薄，先试内嵌 JSON（标准 SPA），命中就不必启动浏览器
		if js := extractEmbeddedJSON(fallbackHTML); js != "" {
			s.debug("fetchPageText 内嵌JSON命中(SPA)，免开浏览器 text_len=%d", len([]rune(js)))
			return truncateText(js, linkMaxRawContent)
		}
		s.debug("fetchPageText 内嵌JSON未命中，将启动浏览器渲染")
	} else if fallbackHTML != "" {
		s.debug("fetchPageText 检测到WAF/极小响应，直接走浏览器渲染")
	}
	s.EnsureBrowser()
	s.browserMu.Lock()
	br := s.browserRenderer
	s.browserMu.Unlock()
	if br == nil {
		s.debug("fetchPageText 浏览器不可用（未找到Chromium），返回空")
		return ""
	}
	s.beginBrowserUse()
	text, _, err := br.Render(rawURL)
	s.endBrowserUse()
	if err != nil {
		s.debug("fetchPageText 浏览器渲染失败 URL=%s err=%v", rawURL, err)
		// 渲染失败（超时/被反爬/登录墙）同样记入低效域名，避免次次白试
		s.markFailDomain(rawURL)
		return ""
	}
	l := len([]rune(text))
	s.debug("fetchPageText 浏览器渲染成功 URL=%s text_len=%d", rawURL, l)
	if l < minRenderUsefulLen {
		// 渲染出来仍是空壳/登录墙：记录域名，短期不再对同域开浏览器
		s.markFailDomain(rawURL)
	}
	if l == 0 {
		return ""
	}
	if isErrorBody(text) {
		s.markFailDomain(rawURL)
		return ""
	}
	// Render 返回纯文本正文，直接截断（标题已由渲染逻辑并入正文）
	return truncateText(text, linkMaxRawContent)
}

// minRenderUsefulLen 渲染后正文达到该长度才算有用，否则视为反爬/登录墙壳并记入低效域名。
const minRenderUsefulLen = 100

// isErrorBody 判断抓到的内容是不是接口错误体（如知乎 403 JSON），这类内容不能当正文。
func isErrorBody(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return false
	}
	return strings.HasPrefix(t, `{"error"`) ||
		strings.HasPrefix(t, `{"code"`) ||
		strings.Contains(t, `"code":40362`) ||
		strings.Contains(t, "您当前请求存在异常") ||
		strings.HasPrefix(t, "403 forbidden")
}

// hostOf 提取 URL 的 host（含端口，便于域名级缓存）
func hostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Host
}

// failDomainTTL 低效域名的记忆时长：期间不再对该域开浏览器渲染
const failDomainTTL = 30 * time.Minute

func (s *System) isFailDomain(rawURL string) bool {
	if h := hostOf(rawURL); h != "" {
		s.failDomainsMu.Lock()
		defer s.failDomainsMu.Unlock()
		if exp, ok := s.failDomains[h]; ok {
			if time.Now().Before(exp) {
				return true
			}
			delete(s.failDomains, h)
		}
	}
	return false
}

func (s *System) markFailDomain(rawURL string) {
	h := hostOf(rawURL)
	if h == "" {
		return
	}
	s.failDomainsMu.Lock()
	defer s.failDomainsMu.Unlock()
	if s.failDomains == nil {
		s.failDomains = make(map[string]time.Time)
	}
	// 懒清理：偶尔清一把过期项，防止长期运行无限增长
	for k, exp := range s.failDomains {
		if time.Now().After(exp) {
			delete(s.failDomains, k)
		}
	}
	s.failDomains[h] = time.Now().Add(failDomainTTL)
	s.debug("fetchPageText 标记低效域名渲染浪费 host=%s（30分钟内跳过）", h)
}

// extractPageContent 从 HTML 提取正文（readability 提取 + SPA 内嵌 JSON 兜底）
func extractPageContent(htmlStr string) (text, title string) {
	text, title = extractMainContent(htmlStr)
	// 薄内容检测：正文很少 → 疑似 SPA 空壳，尝试内嵌 JSON（不再设 HTML 大小门槛，避免漏掉小体积 SPA）
	if len([]rune(text)) < 200 {
		if js := extractEmbeddedJSON(htmlStr); js != "" {
			text = js
		}
	}
	return text, title
}

// composePageText 组装标题+正文并截断
func composePageText(text, title string) string {
	if title != "" {
		return title + "\n" + truncateText(text, linkMaxRawContent)
	}
	return truncateText(text, linkMaxRawContent)
}

// isWAFChallengePage 识别常见 WAF/反爬挑战页（雷池 SafeLine 等），命中后应走浏览器渲染
func isWAFChallengePage(htmlStr string) bool {
	if len(htmlStr) < 1024 {
		return true // 极小响应（<1KB）基本是反爬挑战/空壳，不值得再走内嵌 JSON
	}
	lower := strings.ToLower(htmlStr)
	markers := []string{
		"product_data", "challenge.rivers.chaitin", "safeline", "雷池",
		"slg-", "访问已被拦截", "访问过于频繁", "waf", "security detection",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// extractMainContent readability 式正文提取：优先 article/main，否则按段落密度打分选子树
func extractMainContent(page string) (text, title string) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return "", ""
	}
	title = extractTitle(doc)

	// 优先 <article>/<main> 容器
	if t := textUnder(doc, "article"); len([]rune(t)) >= 40 {
		return compactText(t), title
	}
	if t := textUnder(doc, "main"); len([]rune(t)) >= 40 {
		return compactText(t), title
	}

	// 兜底：段落密度打分，取最高分容器
	best := ""
	bestScore := 0.0
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "nav", "footer", "header", "aside", "form", "svg", "iframe":
				return
			}
			if depth <= 8 && (hasEnoughParagraphs(n) || textLen(n) >= 100) {
				score := densityScore(n)
				if score > bestScore {
					bestScore = score
					best = extractText(n)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, depth+1)
		}
	}
	walk(doc, 0)

	// 最终兜底：无足够 <p> 但正文落在普通 div/span 里的页（此前被判空壳误开浏览器），
	// 直接取文本最长的语义容器（跳过导航），只要文本 >=150 字即视为正文，降低快路径漏判。
	if bestScore == 0 {
		if t := longestTextContainer(doc); len([]rune(t)) >= 150 {
			return compactText(t), title
		}
	}

	if best == "" {
		return "", title
	}
	return compactText(best), title
}

// textLen 节点内纯文本长度（rune）
func textLen(n *html.Node) int {
	return len([]rune(extractText(n)))
}

// longestTextContainer 在整棵树找文本最长的语义容器（跳过已知噪声标签），
// 用于 <p> 少见但正文丰富的页面快路径提取。
func longestTextContainer(doc *html.Node) string {
	best := ""
	bestLen := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "nav", "footer", "header", "aside", "form", "svg", "iframe":
				return
			}
			// 尽量取"叶子级"正文容器：跳过 textarea/input 等表单与空 div 链
			if n.Data == "div" || n.Data == "section" || n.Data == "article" || n.Data == "main" ||
				n.Data == "ul" || n.Data == "ol" || n.Data == "p" {
				if l := textLen(n); l > bestLen && l > 100 {
					bestLen = l
					best = extractText(n)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	// 若整页没有符合标签的容器，退而取最长的单 <p> / 文本块，避免漏掉纯文本页
	if best == "" {
		bestLen = 0
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode && n.Data == "p" {
				if l := textLen(n); l > bestLen && l > 80 {
					bestLen = l
					best = extractText(n)
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
	}
	return best
}

func extractTitle(n *html.Node) string {
	var walk func(*html.Node) string
	walk = func(n *html.Node) string {
		if n.Type == html.ElementNode {
			if n.Data == "title" {
				if c := n.FirstChild; c != nil && c.Type == html.TextNode {
					return strings.TrimSpace(c.Data)
				}
			}
			if n.Data == "meta" {
				var prop, content string
				for _, a := range n.Attr {
					switch a.Key {
					case "property", "name":
						prop = a.Val
					case "content":
						content = a.Val
					}
				}
				if prop == "og:title" && content != "" {
					return strings.TrimSpace(content)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if t := walk(c); t != "" {
				return t
			}
		}
		return ""
	}
	return walk(n)
}

// textUnder 提取指定标签下的纯文本
func textUnder(n *html.Node, tag string) string {
	var walk func(*html.Node) string
	walk = func(n *html.Node) string {
		if n.Type == html.ElementNode && n.Data == tag {
			return extractText(n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if t := walk(c); t != "" {
				return t
			}
		}
		return ""
	}
	return walk(n)
}

// extractText 提取节点纯文本（跳过脚本/样式/导航等）
func extractText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
		case html.ElementNode:
			switch n.Data {
			case "script", "style", "noscript", "nav", "footer", "header", "aside", "form", "svg", "iframe", "button", "select":
				return
			case "p", "div", "br", "li", "h1", "h2", "h3", "h4", "h5", "h6", "tr":
				b.WriteString("\n")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// hasEnoughParagraphs 是否含足够段落（用于候选容器筛选）
func hasEnoughParagraphs(n *html.Node) bool {
	count := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "p" {
			count++
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return count >= 2
}

// densityScore 文本密度启发式打分
func densityScore(n *html.Node) float64 {
	text := extractText(n)
	r := []rune(text)
	if len(r) < 80 {
		return 0
	}
	return float64(len(r)) * (1 + float64(paragraphCount(n)))
}

func paragraphCount(n *html.Node) int {
	count := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "p" {
			count++
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return count
}

// compactText 合并空白行，去掉空行
func compactText(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

// ── 内嵌 JSON 兜底（SPA）──

// extractEmbeddedJSON 从页面脚本中提取 __NEXT_DATA__ / __INITIAL_STATE__ 等 JSON，
// 展平其中字符串值作为正文兜底。
func extractEmbeddedJSON(page string) string {
	var candidates []string
	reNext := regexp.MustCompile(`<script[^>]*id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	if m := reNext.FindStringSubmatch(page); len(m) > 1 {
		candidates = append(candidates, m[1])
	}
	reInit := regexp.MustCompile(`<script[^>]*id="__INITIAL_STATE__"[^>]*>(.*?)</script>`)
	if m := reInit.FindStringSubmatch(page); len(m) > 1 {
		candidates = append(candidates, m[1])
	}
	reLD := regexp.MustCompile(`<script[^>]*type="application/ld\+json"[^>]*>(.*?)</script>`)
	for _, m := range reLD.FindAllStringSubmatch(page, -1) {
		if len(m) > 1 {
			candidates = append(candidates, m[1])
		}
	}
	for _, raw := range candidates {
		if t := flattenJSON(raw); len([]rune(t)) > 100 {
			return truncateText(t, linkMaxRawContent)
		}
	}
	return ""
}

// flattenJSON 解析 JSON 并展平字符串字段
func flattenJSON(raw string) string {
	raw = strings.TrimSpace(raw)
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return ""
	}
	var b bytes.Buffer
	flattenValue(v, &b, 0)
	return compactText(b.String())
}

func flattenValue(v any, b *bytes.Buffer, depth int) {
	if depth > 8 {
		return
	}
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); s != "" {
			b.WriteString(s)
			b.WriteString("\n")
		}
	case map[string]any:
		for _, val := range t {
			flattenValue(val, b, depth+1)
		}
	case []any:
		for _, val := range t {
			flattenValue(val, b, depth+1)
		}
	}
}
